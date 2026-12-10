"""Build and sign a Sub2API session moderation package with an Ed25519 PEM key."""

import argparse
import base64
import hashlib
import json
import os
from pathlib import Path
import subprocess
import tempfile
import zipfile

from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
from cryptography.hazmat.backends import default_backend


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--key', required=True, type=Path)
    parser.add_argument('--key-id', required=True)
    parser.add_argument('--output', required=True, type=Path)
    parser.add_argument('--platform', action='append', choices=['linux-amd64', 'linux-arm64', 'windows-amd64'])
    parser.add_argument('--tested-host', action='append', default=[])
    args = parser.parse_args()
    key = serialization.load_pem_private_key(args.key.read_bytes(), None, default_backend())
    if not isinstance(key, Ed25519PrivateKey):
        parser.error('an Ed25519 private key is required')

    source = Path(__file__).resolve().parent
    host_version = (source.parent / 'server' / 'VERSION').read_text(encoding='utf-8').strip()
    platforms = args.platform or ['linux-amd64', 'linux-arm64']
    manifest = {
        'schema_version': 1,
        'id': 'sub2api.session-moderation',
        'name': '会话审核 / Session Moderation',
        'version': '1.0.0',
        'requires': {
            'sub2api': f'>={host_version}',
            'recommended_sub2api_version': host_version,
            'tested_sub2api_versions': args.tested_host,
            'plugin_protocol': 1, 'transport_api': 1, 'ui_bridge': 1,
        },
        'capabilities': [{'id': 'gateway.session_moderation.v1', 'platform': 'gateway', 'account_type': 'session'}],
        'runtimes': {},
        'ui': {'entrypoint': 'ui/index.html'},
        'files': {},
    }

    output = args.output.resolve()
    output.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=output.parent) as scratch:
        temporary = Path(scratch) / 'package.zip'
        with zipfile.ZipFile(temporary, 'w', compression=zipfile.ZIP_DEFLATED) as archive:
            def add(path, file):
                data = file.read_bytes()
                manifest['files'][path] = hashlib.sha256(data).hexdigest()
                archive.writestr(path, data)

            for platform in sorted(set(platforms)):
                goos, goarch = platform.split('-')
                binary = 'session-moderation' + ('.exe' if goos == 'windows' else '')
                target = Path(scratch) / binary
                subprocess.run(
                    ['go', 'build', '-trimpath', '-ldflags=-s -w', '-o', str(target), './cmd/session-moderation-plugin'],
                    check=True, cwd=source.parent.parent,
                    env={**os.environ, 'GOOS': goos, 'GOARCH': goarch, 'CGO_ENABLED': '0', 'GOTOOLCHAIN': 'auto'},
                )
                path = f'runtimes/{platform}/{binary}'
                manifest['runtimes'][platform] = {'path': path}
                add(path, target)
            for file in sorted((source / 'ui').rglob('*')):
                if file.is_file():
                    add(file.relative_to(source).as_posix(), file)
            manifest_bytes = json.dumps(manifest, ensure_ascii=False, indent=2).encode('utf-8')
            archive.writestr('manifest.json', manifest_bytes)
            archive.writestr('signature.json', json.dumps({
                'algorithm': 'ed25519', 'key_id': args.key_id,
                'signature': base64.b64encode(key.sign(manifest_bytes)).decode('ascii'),
            }))
        temporary.replace(output)
    public_key = key.public_key().public_bytes(serialization.Encoding.Raw, serialization.PublicFormat.Raw)
    print(base64.b64encode(public_key).decode('ascii'))


if __name__ == '__main__':
    main()
