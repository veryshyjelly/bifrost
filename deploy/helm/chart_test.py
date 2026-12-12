"""Validate the actual rendered manifests, without cluster access."""
from pathlib import Path
import subprocess
import unittest

import yaml

CHART = Path(__file__).with_name('bifrost')


def render(phase, *options):
    raw = subprocess.check_output([
        'helm', 'template', 'fixture', str(CHART), '--set', f'phase={phase}',
        '--namespace', 'fixture-ns', '--set', 'existingSecret=external', '--set', 'storageClass=local', *options,
    ], stderr=subprocess.PIPE)
    return {(obj['kind'], obj['metadata']['name']): obj for obj in yaml.safe_load_all(raw)}


class ChartTest(unittest.TestCase):
    def test_reject_invalid_phase(self):
        with self.assertRaises(subprocess.CalledProcessError):
            render('dispatch')

    def test_refresh_telegram_dns_without_changing_openwa(self):
        with self.assertRaises(subprocess.CalledProcessError):
            render('run', '--set-string', 'telegramCallbackSuffix=invalid.name')
        for phase in ('storage', 'providers', 'serve', 'run'):
            docs = render(phase, '--set-string', 'telegramCallbackSuffix=move-2')
            self.assertEqual(docs['Service', 'bifrost']['spec'], docs['Service', 'bifrost-move-2']['spec'])
        pod = docs['Deployment', 'bifrost']['spec']['template']['spec']
        env = {v['name']: v.get('value') for v in pod['containers'][0]['env']}
        self.assertEqual(env['TELEGRAM_CALLBACK_URL'], 'http://bifrost-move-2.fixture-ns.svc.cluster.local:3210')
        self.assertEqual(env['BRIDGE_CALLBACK_URL'], 'http://bifrost:3210')

    def test_phases(self):
        for phase in ('storage', 'providers', 'serve', 'run'):
            with self.subTest(phase=phase):
                docs = render(phase)
                expected = {'postgres'}
                if phase != 'storage':
                    expected.update(('redis', 'telegram-api', 'openwa'))
                if phase in ('serve', 'run'):
                    expected.add('bifrost')
                self.assertEqual({n for k, n in docs if k == 'Deployment'}, expected)
                self.assertEqual({n for k, n in docs if k == 'Service'}, expected | {'bifrost'})
                self.assertFalse(any(k in ('Secret', 'Ingress') for k, _ in docs))
                pvcs = [doc for (kind, _), doc in docs.items() if kind == 'PersistentVolumeClaim']
                self.assertEqual(len(pvcs), 5)
                for claim in pvcs:
                    self.assertEqual(claim['metadata']['annotations']['helm.sh/resource-policy'], 'keep')
                    self.assertEqual(claim['spec']['storageClassName'], 'local')
                for name in expected:
                    service = docs['Service', name]['spec']
                    self.assertEqual(service['type'], 'ClusterIP')
                    spec = docs['Deployment', name]['spec']
                    self.assertEqual(spec['replicas'], 1)
                    self.assertEqual(spec['strategy']['type'], 'Recreate')
                    self.assertEqual(service['selector'], spec['template']['metadata']['labels'])
                    pod = spec['template']['spec']
                    self.assertFalse(pod['automountServiceAccountToken'])
                    for container in pod['containers'] + pod.get('initContainers', []):
                        for item in container.get('env', []):
                            if 'valueFrom' in item:
                                self.assertEqual(item['valueFrom']['secretKeyRef']['name'], 'external')
                if 'bifrost' not in expected:
                    continue
                self.assertTrue(docs['Service', 'bifrost']['spec']['publishNotReadyAddresses'])
                pod = docs['Deployment', 'bifrost']['spec']['template']['spec']
                self.assertEqual(pod['initContainers'][0]['args'], ['migrate'])
                bridge = pod['containers'][0]
                self.assertEqual(bridge['args'], [phase])
                env = {v['name']: v.get('value') for v in bridge['env']}
                self.assertEqual(env['BRIDGE_INGRESS_ENABLED'], str(phase == 'run').lower())
                self.assertEqual(env['BRIDGE_CALLBACK_URL'], 'http://bifrost:3210')
                self.assertEqual(env['TELEGRAM_CALLBACK_URL'], 'http://bifrost.fixture-ns.svc.cluster.local:3210')
                self.assertEqual(env['MAX_MEDIA_BYTES'], '104857600')
                self.assertIn('$(POSTGRES_PASSWORD)', env['DATABASE_URL'])
                self.assertEqual(bridge['readinessProbe']['httpGet']['path'],
                                 '/readyz' if phase == 'run' else '/healthz')
                mounts = {m['mountPath']: m for m in bridge['volumeMounts']}
                self.assertTrue(mounts['/telegram-data']['readOnly'])
                self.assertFalse(mounts['/media'].get('readOnly', False))


if __name__ == '__main__':
    unittest.main()
