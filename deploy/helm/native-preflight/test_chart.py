"""Offline rendering only. No kubeconfig, credentials or network required."""
from pathlib import Path
import subprocess
import unittest

import yaml


def render(phase, *extra):
    raw = subprocess.check_output([
        'helm', 'template', 'fixture', str(Path(__file__).parent),
        '--set', 'phase=' + phase, '--set', 'deviceSecret=device',
        '--set', 'bridgeSecret=bridge', '--set', 'image=fixture@sha256:' + 'a'*64,
        *extra], stderr=subprocess.PIPE)
    return list(yaml.safe_load_all(raw))


class NativeChart(unittest.TestCase):
    def test_offline(self):
        self.assertEqual(render('offline'), [])
        for args in [('paired-check', '--set', 'bridgeSecret='), ('run',), ('pair',), ('init', '--set', 'image=latest'),
                     ('check', '--set', 'deviceSecret=bridge')]:
            with self.assertRaises(subprocess.CalledProcessError):
                render(*args)

    def test_isolation(self):
        for phase in ('init', 'check', 'inbox-init', 'inbox-check', 'paired-check', 'migrate', 'diagnostic'):
            doc, = render(phase)
            spec = doc['spec']
            pod = spec['template']['spec']
            self.assertFalse(pod['automountServiceAccountToken'])
            container, = pod['containers']
            self.assertNotIn('envFrom', container)
            device = phase not in ('diagnostic', 'migrate')
            binary = 'native-store' if device else 'bifrost'
            self.assertEqual(container['command'], ['/usr/local/bin/' + binary])
            self.assertEqual(container['args'], ['serve' if phase == 'diagnostic' else phase])
            refs = {item['name']: item['valueFrom']['secretKeyRef']['name']
                    for item in container['env'] if 'valueFrom' in item}
            if phase == 'diagnostic':
                self.assertEqual((doc['kind'], spec['replicas'], spec['strategy']['type']),
                                 ('Deployment', 1, 'Recreate'))
                self.assertEqual({v['name']: v['value'] for v in container['env'] if 'value' in v},
                                 {'BRIDGE_INGRESS_ENABLED': 'false', 'BRIDGE_BIND_HOST': '127.0.0.1'})
                self.assertEqual(set(refs.values()), {'bridge'})
            else:
                self.assertEqual((doc['kind'], pod['restartPolicy'], spec['backoffLimit']),
                                 ('Job', 'Never', 0))
                expected = {'BIFROST_DEVICE_DATABASE_URL': 'device'} if device else {'DATABASE_URL': 'bridge'}
                if phase == 'paired-check':
                    expected.update(dict.fromkeys(['DATABASE_URL', 'BRIDGE_ENCRYPTION_KEY',
                                                   'BIFROST_ACCOUNT_ID', 'BIFROST_EXPECTED_PHONE'], 'bridge'))
                self.assertEqual(refs, expected)
                for item in container['env']:
                    self.assertEqual(item['valueFrom']['secretKeyRef']['key'], item['name'])


if __name__ == '__main__':
    unittest.main()
