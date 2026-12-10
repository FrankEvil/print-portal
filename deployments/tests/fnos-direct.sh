#!/bin/bash
# Run from any directory. Uses a private temporary directory, no NAS or Docker.
set -eu
root=$(cd "$(dirname "$0")/../.." && pwd)
package="$root/deployments/fnos-app/print-portal/fnos"
. "$package/cmd/direct-settings"
. "$root/deployments/fnos-direct-env.sh"
tmpdir=$(mktemp -d)
trap 'rm -rf -- "$tmpdir"' EXIT
export PRINT_PORTAL_AUTH_MODE=fnos PRINT_PORTAL_DIRECT_CONFIG_DIR="$tmpdir/private"
fixture=synthetic-print-portal-test-token-0000000001
fixture2=synthetic-print-portal-test-token-0000000002
fixture_short_ok='Ab3#9x'
fixture_sym='SynTh3t1c#Token^2026@Print!Portal$99'

# Missing mount, fresh install, or repeated upgrades must not create a key
# or opt in. An inherited environment variable cannot open the packaged FPK.
PRINT_PORTAL_DIRECT_ENABLED=true
load_fnos_direct_env
[[ $PRINT_PORTAL_DIRECT_ENABLED == false ]]
# Use the real upgrade hooks on a new private pkgvar; no container is touched.
(
    . "$package/cmd/service-setup"
    export TRIM_PKGVAR="$tmpdir/upgrade-pkgvar" PRINT_PORTAL_SKIP_PREPULL=1
    service_preupgrade
    service_postupgrade
    [[ -d $TRIM_PKGVAR/direct-access && ! -e $TRIM_PKGVAR/direct-access/enabled ]]
)
direct_init_directory "$PRINT_PORTAL_DIRECT_CONFIG_DIR"
[[ ! -e $PRINT_PORTAL_DIRECT_CONFIG_DIR/enabled && ! -e $ADMIN_TOKEN_FILE ]]

# Validate the actual configuration form and packaging stubs.
python3 - "$package" "$root" <<'PY'
import json, pathlib, sys
pkg, root = map(pathlib.Path, sys.argv[1:])
items = {x.get('field'): x for s in json.loads((pkg/'wizard/config').read_text()) for x in s['items']}
assert items['wizard_direct_action']['initValue'] == 'keep'
assert items['wizard_direct_token']['type'] == 'password' and 'initValue' not in items['wizard_direct_token']
assert [o['value'] for o in items['wizard_direct_action']['options']] == ['keep','enable','disable']
json.loads((pkg/'wizard/install').read_text())
compose = (pkg/'docker/docker-compose.yaml').read_text()
for val in ('${TRIM_PKGVAR:?}/direct-access:/run/print-portal-direct:ro', 'PRINT_PORTAL_DIRECT_CONFIG_DIR=/run/print-portal-direct', 'PRINTD_ADDR=0.0.0.0:8088','PRINTD_SOCKET=/run/print-portal/app.sock','PRINT_PORTAL_IPP_ADDR=0.0.0.0:8631'):
    assert val in compose
for path in ('Dockerfile','Dockerfile.fnos','Dockerfile.local'):
    assert 'COPY deployments/fnos-direct-env.sh /usr/local/lib/print-portal/fnos-direct-env.sh' in (root/'deployments'/path).read_text()
PY
# Exercise the package validation entry point without a real host path,
# including an empty PATH matching fnOS's curated lifecycle environment,
# unset TRIM_TEMP_LOGFILE, and password-manager symbol tokens.
env -i PATH="" wizard_direct_action=enable wizard_direct_token=short TRIM_TEMP_LOGFILE="$tmpdir/wizard-msg" /bin/bash "$package/cmd/config_init" 2>/dev/null && exit 1
[[ -s $tmpdir/wizard-msg ]]
env -i PATH="" wizard_direct_action=enable wizard_direct_token=short /bin/bash "$package/cmd/config_init" 2>"$tmpdir/no-logfile-err" && exit 1
[[ -s $tmpdir/no-logfile-err ]]
: > "$tmpdir/wizard-msg"
env -i PATH="" wizard_direct_action=enable wizard_direct_token="$fixture" TRIM_TEMP_LOGFILE="$tmpdir/wizard-msg" /bin/bash "$package/cmd/config_init"
[[ ! -s $tmpdir/wizard-msg ]]
env -i PATH="" wizard_direct_action=enable wizard_direct_token="$fixture_sym" /bin/bash "$package/cmd/config_init"
env -i PATH="" wizard_direct_action=enable wizard_direct_token="$fixture_short_ok" /bin/bash "$package/cmd/config_init"
env -i PATH="" wizard_direct_action=enable wizard_direct_token="has space ${fixture}" /bin/bash "$package/cmd/config_init" 2>/dev/null && exit 1
if env -i PATH="" TRIM_PKGVAR= TRIM_TEMP_LOGFILE="$tmpdir/wizard-msg" /bin/bash "$package/cmd/config_callback" 2>/dev/null; then exit 1; fi
[[ -s $tmpdir/wizard-msg ]]
if env -i PATH="" TRIM_PKGVAR= /bin/bash "$package/cmd/config_callback" 2>"$tmpdir/no-logfile-cb-err"; then exit 1; fi
[[ -s $tmpdir/no-logfile-cb-err ]]
[[ "$(TRIM_PKGVAR=/vol1/@appdata/print-portal direct_resolve_pkgvar)" == "/vol1/@appdata/print-portal" ]]
[[ "$(TRIM_PKGVAR=/usr/local/apps/@appdata/print-portal direct_resolve_pkgvar)" == "/usr/local/apps/@appdata/print-portal" ]]
if TRIM_PKGVAR=/tmp/untrusted-pkgvar direct_resolve_pkgvar >/dev/null; then exit 1; fi

# An invalid reconfiguration is rejected before mutating the old selection.
wizard_direct_action=enable
wizard_direct_token=short
wizard_direct_public_url='https://print.example.test'
if direct_write_wizard "$PRINT_PORTAL_DIRECT_CONFIG_DIR" 2>"$tmpdir/err"; then exit 1; fi
[[ ! -e $ADMIN_TOKEN_FILE ]]
wizard_direct_token=$fixture
for bad_url in 'ftp://print.example.test' 'https://print.example.test:99999' 'https://user@print.example.test' 'https://print.example.test/path'; do
    if wizard_direct_public_url="$bad_url" direct_validate_wizard 2>"$tmpdir/err"; then exit 1; fi
done
wizard_direct_public_url='http://192.168.2.30:8088/' direct_validate_wizard
wizard_direct_public_url='https://print.example.test:9443/'
direct_write_wizard "$PRINT_PORTAL_DIRECT_CONFIG_DIR"
load_fnos_direct_env
[[ $PRINT_PORTAL_DIRECT_ENABLED == true && $PRINT_PORTAL_DIRECT_PUBLIC_URL == "$wizard_direct_public_url" ]]
[[ $(cat "$ADMIN_TOKEN_FILE") == "$fixture" ]]
python3 - "$PRINT_PORTAL_DIRECT_CONFIG_DIR" <<'PY'
import pathlib, stat, sys
p = pathlib.Path(sys.argv[1])
assert stat.S_IMODE(p.stat().st_mode) == 0o700
for f in ('enabled','admin-token','public-url'):
    assert stat.S_IMODE((p/f).stat().st_mode) == 0o600
PY
# No reset on upgrade. 'Keep' is non-mutating, and rotation requires an
# explicit new token. The application reads the files again only on restart.
direct_init_directory "$PRINT_PORTAL_DIRECT_CONFIG_DIR"
wizard_direct_action=keep direct_write_wizard "$PRINT_PORTAL_DIRECT_CONFIG_DIR"
load_fnos_direct_env
[[ $(cat "$ADMIN_TOKEN_FILE") == "$fixture" ]]
wizard_direct_token="$fixture2" wizard_direct_public_url='' direct_write_wizard "$PRINT_PORTAL_DIRECT_CONFIG_DIR"
load_fnos_direct_env
[[ $PRINT_PORTAL_DIRECT_ENABLED == true && -z $PRINT_PORTAL_DIRECT_PUBLIC_URL && $(cat "$ADMIN_TOKEN_FILE") == "$fixture2" ]]
wizard_direct_token="$fixture_sym" wizard_direct_public_url='' direct_write_wizard "$PRINT_PORTAL_DIRECT_CONFIG_DIR"
load_fnos_direct_env
[[ $PRINT_PORTAL_DIRECT_ENABLED == true && -z $PRINT_PORTAL_DIRECT_PUBLIC_URL && $(cat "$ADMIN_TOKEN_FILE") == "$fixture_sym" ]]
wizard_direct_action=disable direct_write_wizard "$PRINT_PORTAL_DIRECT_CONFIG_DIR"
load_fnos_direct_env
[[ $PRINT_PORTAL_DIRECT_ENABLED == false ]]
# A missing key or malformed switch leaves the FPK's gateway-only fallback.
printf '%s\n' true > "$PRINT_PORTAL_DIRECT_CONFIG_DIR/enabled"
mv "$ADMIN_TOKEN_FILE" "$tmpdir/saved"
load_fnos_direct_env 2>"$tmpdir/err"
[[ $PRINT_PORTAL_DIRECT_ENABLED == false ]]
printf '%s\n' invalid > "$PRINT_PORTAL_DIRECT_CONFIG_DIR/enabled"
load_fnos_direct_env 2>"$tmpdir/err"
[[ $PRINT_PORTAL_DIRECT_ENABLED == false ]]
# Standalone doesn't consume FPK's flag or mount.
export PRINT_PORTAL_AUTH_MODE=token
unset PRINT_PORTAL_DIRECT_ENABLED ADMIN_TOKEN_FILE
load_fnos_direct_env
[[ -z ${PRINT_PORTAL_DIRECT_ENABLED:-} && -z ${ADMIN_TOKEN_FILE:-} ]]
# Build the actual fpk in a throwaway checkout-shaped fixture. Do not replace
# production dist artefacts or pull/tag a real Docker image.
staged="$tmpdir/package-fixture"
mkdir -p "$staged/scripts" "$staged/deployments/fnos-app/print-portal"
cp "$root/scripts/build-fpk.sh" "$staged/scripts/"
cp -R "$package" "$staged/deployments/fnos-app/print-portal/"
VERSION=0.0.0-fixture bash "$staged/scripts/build-fpk.sh" >/dev/null
python3 - "$staged/dist/print-portal_0.0.0-fixture_all.fpk" <<'PYCODE'
import hashlib, io, json, sys, tarfile
with tarfile.open(sys.argv[1]) as fpk:
    for key in ['config_init', 'config_callback', 'service-setup']:
        assert fpk.getmember('cmd/'+key).mode & 0o111
    assert fpk.getmember('cmd/direct-settings').mode & 0o444
    assert json.load(fpk.extractfile('wizard/config'))[0]['items']
    payload = fpk.extractfile('app.tgz').read()
    manifest = fpk.extractfile('manifest').read().decode()
    assert hashlib.md5(payload).hexdigest() in manifest
    assert '0.0.0-fixture' in manifest
    assert 'platform        = all' in manifest
    assert not any(p.name.endswith('admin-token') for p in fpk)
with tarfile.open(fileobj=io.BytesIO(payload)) as app:
    packed = app.extractfile('docker/docker-compose.yaml').read().decode()
    assert 'frankevil/print-portal:0.0.0-fixture' in packed
    assert '${VERSION}' not in packed
    assert 'direct-access:/run/print-portal-direct:ro' in packed
PYCODE
echo 'PASS fnOS Direct: configuration lifecycle and isolated FPK build/archive'
