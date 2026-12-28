import re
import subprocess
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
CLOUDRUN_DIR = Path(__file__).resolve().parent


class CloudRunPackagingTests(unittest.TestCase):
    def test_dockerignore_excludes_secrets_and_state_but_keeps_web_dist(self):
        content = (ROOT / ".dockerignore").read_text(encoding="utf-8")
        lines = {line.strip() for line in content.splitlines() if line.strip() and not line.strip().startswith("#")}
        for required in (".git", ".env", ".env.*", ".m-factory", "bin", "*.db", "controlplane/web/node_modules"):
            self.assertIn(required, lines, f".dockerignore missing {required}")
        self.assertNotIn("controlplane/web/dist", lines)

    def test_dockerfile_is_lean_verified_and_non_root(self):
        text = (CLOUDRUN_DIR / "Dockerfile").read_text(encoding="utf-8")
        stages = re.split(r"(?m)^FROM ", text)[1:]
        self.assertEqual(len(stages), 2, "expected two-stage Dockerfile")
        builder, runtime = "FROM " + stages[0], "FROM " + stages[1]

        # Builder runs with pipefail and downloads no code-host CLI.
        self.assertIn("pipefail", builder)
        self.assertIn("CGO_ENABLED=0", builder)
        self.assertNotIn("cli/cli/releases", text)

        # Runtime stage has no curl, kubectl, or git, runs as non-root UID 1000,
        # keeps /srv/m-factory owned by root:root (read-only to UID 1000),
        # and directs writable paths to /tmp.
        self.assertIn("ca-certificates", runtime)
        for forbidden in ("curl", "kubectl", "git ", "apt-get install -y --no-install-recommends ca-certificates git"):
            self.assertNotIn(forbidden, runtime)
        self.assertIn("install -d -o root -g root -m 0755 /srv/m-factory", runtime)
        self.assertIn("USER 1000:1000", runtime)
        self.assertIn("HOME=/tmp/m-factory-home", runtime)
        self.assertNotIn("/usr/local/bin/gh", runtime)
        self.assertIn('ENTRYPOINT ["m-factory"]', runtime)

    def test_example_dockerfile_and_config_have_no_secrets(self):
        example_df = (CLOUDRUN_DIR / "Dockerfile.example").read_text(encoding="utf-8")
        self.assertIn("FROM ghcr.io/codedone-organization/m-factory:", example_df)
        self.assertIn("COPY --chmod=0644 config.yaml /srv/m-factory/config.yaml", example_df)
        self.assertIn("COPY --chmod=0755 factory/ /srv/m-factory/factory/", example_df)

        example_cfg = (CLOUDRUN_DIR / "config.example.yaml").read_text(encoding="utf-8")
        self.assertIn("trusted_proxy_hops: 1", example_cfg)
        self.assertIn("url: https://gitea.example.com", example_cfg)
        for secret_key in ("client_secret:", "database:", "mch_", "  token: "):
            self.assertNotIn(secret_key, example_cfg)

    def test_deploy_script_syntax_and_flags(self):
        script = CLOUDRUN_DIR / "deploy.sh"
        text = script.read_text(encoding="utf-8")
        self.assertIn("set -euo pipefail", text)
        for required_flag in (
            "--min-instances=1",
            "--max-instances=1",
            "--no-cpu-throttling",
            "--memory=512Mi",
            "--timeout=120",
            "--set-secrets=",
        ):
            self.assertIn(required_flag, text)
        proc = subprocess.run(["bash", "-n", str(script)], capture_output=True, text=True)
        self.assertEqual(proc.returncode, 0, proc.stderr)


if __name__ == "__main__":
    unittest.main()
