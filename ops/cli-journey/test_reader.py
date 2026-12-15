import contextlib
import io
import json
import os
from pathlib import Path
import runpy
import unittest
from unittest.mock import patch, Mock

reader = runpy.run_path(
    str(Path(__file__).resolve().parents[2] / "scripts" / "cli-journey-key.py")
)["read"]


class ReaderTests(unittest.TestCase):
    def call(self, record, version="", error=None):
        aws = Mock(return_value={"SecretString": json.dumps(record)}, side_effect=error)
        output = Mock()
        with (
            patch.dict(
                os.environ,
                ROTATION_VERSION=version,
                EXPECTED_OWNER="expected",
                BOOTSTRAP_KEY="lv_live_" + "b" * 43,
            ),
            patch.dict(reader.__globals__, aws=aws, output=output),
            contextlib.redirect_stdout(io.StringIO()),
        ):
            reader()
        return aws.call_args.args, output

    def test_pending_is_bound_to_version(self):
        value = "lv_live_" + "a" * 43
        args, out = self.call(dict(owner="expected", api_key=value), "a" * 64)
        self.assertEqual(
            args[-4:], ("--version-stage", "AWSPENDING", "--version-id", "a" * 64)
        )
        out.assert_called_once_with("key", value)

    def test_no_fallback_on_error(self):
        with self.assertRaises(TimeoutError):
            self.call({}, error=TimeoutError())
        with self.assertRaises(RuntimeError):
            self.call(dict(owner="wrong", api_key="lv_live_" + "x" * 43))
        with self.assertRaises(RuntimeError):
            self.call({}, version="wrong")

    def test_default_stage(self):
        args, out = self.call(dict(owner="expected", api_key="lv_live_" + "a" * 43))
        self.assertEqual(args[-2:], ("--version-stage", "AWSCURRENT"))
        out.assert_called_once_with("key", "lv_live_" + "a" * 43)
