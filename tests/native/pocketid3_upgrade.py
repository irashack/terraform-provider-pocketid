"""Upgrade proof across Pocket ID 3 (TESTING.md, "Upgrading across Pocket ID 3").

Usage: pocketid3_upgrade.py LOCAL_POCKETID_SCRIPT NEW_BINARY_DIR WORK_DIR MIRROR_DIR

Provider 3.2.4 (from a filesystem mirror holding its verified release archive)
applies a configuration on Pocket ID 2.19.3; the same data directory is then
started on Pocket ID 3.0.0, which upgrades the database, and the new build
(a dev override of NEW_BINARY_DIR) must plan the 3.2.4 state empty. Synthetic
credentials only; run it by hand, it needs github.com for both servers'
binaries and Pocket ID's upgrade tool."""
import importlib.util, json, os, secrets, subprocess, sys, time, urllib.request
from pathlib import Path

spec = importlib.util.spec_from_file_location("lp", sys.argv[1])
lp = importlib.util.module_from_spec(spec); spec.loader.exec_module(lp)
new_binary_dir = sys.argv[2]
work = Path(sys.argv[3]); (work / "srv" / "data").mkdir(parents=True, exist_ok=True)
tf = work / "tf"; tf.mkdir(exist_ok=True)
token = secrets.token_urlsafe(32)
port = str(lp.free_port()); base = "http://127.0.0.1:" + port
env = {"PATH": os.environ["PATH"], "HOME": str(work), "APP_URL": "http://localhost:1411",
       "ENCRYPTION_KEY": secrets.token_hex(32), "TRUST_PROXY": "false", "VERSION_CHECK_DISABLED": "true",
       "ANALYTICS_DISABLED": "true", "HOST": "127.0.0.1", "PORT": port}
env.update({k: v for k, v in os.environ.items() if k.lower() in ("https_proxy", "http_proxy", "no_proxy", "ssl_cert_file", "ssl_cert_dir")})

def start(version):
    log = open(work / ("server-" + version + ".log"), "ab")
    p = subprocess.Popen([str(lp.binary(version))], cwd=work / "srv", env=env, stdout=log, stderr=subprocess.STDOUT)
    for _ in range(600):
        if p.poll() is not None:
            raise RuntimeError(version + " exited; see its log")
        try:
            with urllib.request.urlopen(base + "/healthz", timeout=1):
                return p
        except Exception:
            time.sleep(0.5)
    p.kill(); raise RuntimeError(version + " not ready")

def stop(p):
    p.terminate(); p.wait(timeout=30)

def tofu(*args, cli=None, check=True):
    e = {k: v for k, v in os.environ.items() if not k.startswith("TF_")}
    e.update(POCKETID_BASE_URL=base, POCKETID_API_TOKEN=token)
    if cli: e["TF_CLI_CONFIG_FILE"] = cli
    r = subprocess.run(["tofu", *args], cwd=tf, env=e, capture_output=True, text=True)
    print("$ tofu " + " ".join(args) + " -> " + str(r.returncode))
    print(r.stdout[-6000:]); print(r.stderr[-3000:])
    if check and r.returncode not in (0, 2): raise RuntimeError("tofu failed")
    return r.returncode

COMMON = '''
resource "pocketid_group" "staff" {
  name          = "staff"
  friendly_name = "Staff"
}
resource "pocketid_user" "alice" {
  username   = "alice"
  email      = "alice@example.invalid"
  first_name = "Alice"
  last_name  = "Example"
  groups     = [pocketid_group.staff.id]
}
resource "pocketid_client" "app" {
  name                = "App"
  callback_urls       = ["https://app.example.invalid/callback"]
  allowed_user_groups = [pocketid_group.staff.id]
  is_group_restricted = true
}
resource "pocketid_client_secret" "app" {
  client_id = pocketid_client.app.id
}
resource "pocketid_scim_service_provider" "app" {
  client_id = pocketid_client.app.id
  endpoint  = "https://scim.example.invalid/v2"
  token     = "synthetic-scim-token"
}
data "pocketid_users" "all" {
  depends_on = [pocketid_user.alice]
}
output "alice_groups" {
  value = [for u in data.pocketid_users.all.users : u.groups if u.username == "alice"]
}
'''
APP_V2 = '''
resource "pocketid_application_config" "this" {
  app_name                 = "Upgrade proof"
  smtp_host                = "smtp.example.invalid"
  smtp_from                = "id@example.invalid"
  smtp_password_wo         = "synthetic-smtp-password"
  smtp_password_wo_version = "1"
  email_verification       = "optional"
}
'''
APP_V3 = APP_V2.replace('email_verification       = "optional"', 'email_verification       = "optional"\n  smtp_enabled             = "true"')

def provider(version_line):
    return 'terraform {\n  required_providers {\n    pocketid = {\n      source = "irashack/pocketid"\n' + version_line + '    }\n  }\n}\nprovider "pocketid" {}\n'

p = start("2.19.3"); stop(p)
lp.seed(next((work / "srv").rglob("pocket-id.db")), token)
p = start("2.19.3")
(tf / "main.tf").write_text(provider('      version = "3.2.4"\n') + COMMON + APP_V2)
old_cli = work / "old.tfrc"
old_cli.write_text('provider_installation {\n  filesystem_mirror {\n    path = "' + sys.argv[4] + '"\n  }\n}\n')
tofu("init", "-input=false", cli=str(old_cli))
tofu("apply", "-auto-approve", "-input=false", cli=str(old_cli))
rc = tofu("plan", "-detailed-exitcode", "-input=false", cli=str(old_cli))
print("3.2.4 on 2.19.3 converged:", rc == 0)
stop(p)

print("starting 3.0.0 on the 2.19.3 data directory (runs the upgrade tool)")
p = start("3.0.0")
cli = work / "dev.tfrc"
cli.write_text('provider_installation {\n  dev_overrides {\n    "registry.opentofu.org/irashack/pocketid" = "' + new_binary_dir + '"\n  }\n  direct {}\n}\n')
(tf / "main.tf").write_text(provider("") + COMMON + APP_V3)
rc = tofu("plan", "-detailed-exitcode", "-input=false", cli=str(cli), check=False)
print("4.0.0 plan on upgraded server, exit:", rc)
tofu("apply", "-auto-approve", "-input=false", cli=str(cli))
rc = tofu("plan", "-detailed-exitcode", "-input=false", cli=str(cli), check=False)
print("4.0.0 converged after apply:", rc == 0)
tofu("output", "-json", cli=str(cli))
stop(p)
