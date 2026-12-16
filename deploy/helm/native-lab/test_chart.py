"""Render only. No cluster, phone, token or provider network required."""
import os
from pathlib import Path
import subprocess
import unittest

import yaml


chart = Path(__file__).resolve().parent
image = 'fixture@sha256:' + 'a' * 64


def render(*extra):
    result = subprocess.check_output([
        'helm', 'template', 'fixture', str(chart), '--set', 'image=' + image,
        '--set', 'bridgeSecret=bridge,deviceSecret=device,telegramSecret=telegram',
        '--set', 'telegramService=telegram-api,telegramClaim=tg,mediaClaim=media',
        *extra], stderr=subprocess.PIPE)
    return list(yaml.safe_load_all(result))


class Lab(unittest.TestCase):
    def test_explicit(self):
        self.assertEqual(render(), [])
        for value in ['phase=run', 'image=latest', 'bridgeSecret=device',
                      'telegramClaim=media', 'telegramService=fixture-worker',
                      'telegramSecret=', 'telegramService=http://external']:
            with self.assertRaises(subprocess.CalledProcessError):
                render('--set', 'phase=secondary-only', '--set', value)

    def test_worker(self):
        service, deploy = render('--set', 'phase=secondary-only')
        self.assertEqual(service['kind'], 'Service')
        spec = deploy['spec']
        self.assertEqual((spec['strategy']['type'], spec['replicas']), ('Recreate', 1))
        self.assertEqual(service['spec']['selector'], spec['template']['metadata']['labels'])
        pod = spec['template']['spec']
        self.assertFalse(pod['automountServiceAccountToken'])
        worker, = pod['containers']
        self.assertEqual(worker['args'], ['run-native-lab'])
        self.assertEqual(worker['image'], image)
        self.assertNotIn('envFrom', worker)
        self.assertEqual(worker['readinessProbe']['httpGet']['path'], '/readyz')
        env = {entry['name']: entry for entry in worker['env']}
        self.assertEqual(env['BRIDGE_CALLBACK_URL']['value'], 'http://fixture-worker:3210')
        self.assertEqual(env['BIFROST_SESSION_ID']['value'], 'secondary-lab')
        self.assertFalse(any(k.startswith('OPENWA') for k in env))
        refs = {k: v['valueFrom']['secretKeyRef']['name'] for k, v in env.items() if 'valueFrom' in v}
        self.assertEqual(refs, {**dict.fromkeys(['DATABASE_URL', 'BIFROST_ACCOUNT_ID',
                             'BRIDGE_ENCRYPTION_KEY', 'BRIDGE_ADMIN_TOKEN', 'BIFROST_EXPECTED_PHONE'], 'bridge'),
                             **dict.fromkeys(['TELEGRAM_MASTER_TOKEN', 'TELEGRAM_OWNER_ID',
                                              'TELEGRAM_MANAGEMENT_CHAT_ID'], 'telegram'),
                             'BIFROST_DEVICE_DATABASE_URL': 'device'})
        mounts = {m['mountPath']: m for m in worker['volumeMounts']}
        self.assertTrue(mounts['/telegram-data']['readOnly'])

    def test_compose(self):
        env = {'PATH': os.environ['PATH'], 'HOME': os.environ['HOME']}
        for key in ('ADMIN_PASSWORD DEVICE_PASSWORD BRIDGE_PASSWORD ENCRYPTION_KEY ADMIN_TOKEN '
                    'ACCOUNT_ID EXPECTED_PHONE TELEGRAM_API_ID TELEGRAM_API_HASH TELEGRAM_MASTER_TOKEN '
                    'TELEGRAM_OWNER_ID TELEGRAM_MANAGEMENT_CHAT_ID').split():
            env['NATIVE_' + key] = 'fixture'
        env.update(NATIVE_WORKER_IMAGE=image, NATIVE_TELEGRAM_IMAGE=image, NATIVE_LAB_DISPATCH='secondary-only')
        result = subprocess.check_output(['docker', 'compose', '--env-file', '/dev/null',
                  '-f', 'compose.native.yaml', '-f', 'compose.native-lab.yaml', '--profile', 'secondary',
                  'config', '--format', 'json'], cwd=chart.parents[2], env=env)
        stack = yaml.safe_load(result)
        self.assertEqual(set(stack['services']), {'worker', 'telegram-api', 'postgres'})
        self.assertTrue(stack['networks']['default']['internal'])
        worker = stack['services']['worker']
        self.assertEqual(worker['command'], ['run-native-lab'])
        self.assertFalse(any(k.startswith('OPENWA') for k in worker['environment']))
        self.assertNotIn('TELEGRAM_API_HASH', worker['environment'])
        self.assertNotIn('TELEGRAM_MASTER_TOKEN', stack['services']['telegram-api']['environment'])
        self.assertFalse(any(s.get('ports') for s in stack['services'].values()))
        mounts = {m['target']: m for m in worker['volumes']}
        self.assertTrue(mounts['/telegram-data']['read_only'])


if __name__ == '__main__':
    unittest.main()
