#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-or-later
"""Check the service examples that ship in source and binary archives."""

from configparser import ConfigParser
from pathlib import Path
import re
import subprocess
import unittest

ROOT = Path(__file__).resolve().parents[1]
APP = "overlook"
COMMAND = "/usr/local/bin/overlook"


class DistributionTests(unittest.TestCase):
    def test_version_and_funding(self):
        self.assertRegex((ROOT / "VERSION").read_text().strip(), r"^\d+\.\d+\.\d+$")
        self.assertEqual((ROOT / ".github/FUNDING.yml").read_text(), "ko_fi: airencracken\n")
        self.assertIn("https://ko-fi.com/airencracken", (ROOT / "README.md").read_text())

    def test_service_managers_agree_on_command_and_data(self):
        script = ROOT / "deploy/openrc" / APP
        subprocess.run(["sh", "-n", script], check=True)
        openrc = script.read_text()
        config = ConfigParser(interpolation=None)
        config.optionxform = str
        service = ROOT / "deploy/systemd" / (APP + ".service")
        self.assertEqual(config.read(service), [str(service)])
        values = config["Service"]
        self.assertEqual(values["User"], APP)
        self.assertEqual(values["Group"], APP)
        self.assertEqual(values["StateDirectory"], APP)
        self.assertEqual(values["StateDirectoryMode"], "0700")
        self.assertEqual(values["WorkingDirectory"], "/var/lib/" + APP)
        self.assertEqual(values["ExecStart"], COMMAND)
        command, _, args = COMMAND.partition(" ")
        self.assertIn(f'command="{command}"', openrc)
        self.assertIn(f'command_user="{APP}:{APP}"', openrc)
        self.assertIn("/var/lib/" + APP, openrc)
        self.assertIn("umask 0077", openrc)
        self.assertIn("checkpath --directory --mode 0700", openrc)
        if args:
            self.assertIn(f'command_args="{args}"', openrc)
            self.assertEqual(values["Environment"], "DEX_SESSIONS_ENABLED=true")
            self.assertIn("DEX_SESSIONS_ENABLED=true", openrc)
            self.assertEqual(config["Unit"]["ConditionPathExists"], "/var/lib/comfysso/dex.json")
        else:
            openrc_config = ROOT / "deploy/openrc" / (APP + ".conf")
            env = ROOT / "deploy/systemd" / (APP + ".env")
            self.assertEqual(openrc_config.read_text(), env.read_text())
            self.assertIn('OVERLOOK_ADDR="127.0.0.1:8086"', env.read_text())
            self.assertEqual(values["EnvironmentFile"], "-/etc/overlook/overlook.env")
            for name in re.findall(r"^#? ?(OVERLOOK_\w+)=", env.read_text(), re.M):
                self.assertRegex(openrc, rf"(?m)^export .*\b{name}\b")

    def test_terminal_options_are_disabled_by_default_and_documented(self):
        if APP != "overlook":
            return
        defaults = (ROOT / "deploy/systemd/overlook.env").read_text()
        guide = (ROOT / "docs/terminal.md").read_text()
        manual = (ROOT / "docs/overlook.1").read_text()
        self.assertIn(".TH OVERLOOK 1", manual)
        for option in ("OVERLOOK_SSH_ADDR", "OVERLOOK_SSH_HOST_KEY", "OVERLOOK_TERMINAL_ACCESS_FILE"):
            with self.subTest(option=option):
                self.assertRegex(defaults, rf"(?m)^# {option}=")
                self.assertNotRegex(defaults, rf"(?m)^{option}=")
                self.assertIn(option, guide)
                self.assertIn(option, manual)


if __name__ == "__main__":
    unittest.main()
