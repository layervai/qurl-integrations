"""No live account, credentials, or AWS dependencies required."""

import datetime as dt
import json
import os
import sys
import unittest
from unittest.mock import patch, Mock

with patch.dict(sys.modules, boto3=Mock()):
    import rotation as r


class Store:
    def __init__(self):
        self.labels = {"AWSCURRENT": "old"}
        self.values = {"old": {"key_id": "key_old"}}

    def describe_secret(self, **kwargs):
        return {
            "VersionIdsToStages": {
                v: [k for k, value in self.labels.items() if value == v]
                for v in self.values
            }
        }

    def get_secret_value(self, VersionStage, **kwargs):
        return {"SecretString": json.dumps(self.values[self.labels[VersionStage]])}

    def put_secret_value(
        self, VersionStages, SecretString, ClientRequestToken="intent", **kwargs
    ):
        self.labels[VersionStages[0]] = ClientRequestToken
        self.values[ClientRequestToken] = json.loads(SecretString)

    def update_secret_version_stage(
        self, VersionStage, RemoveFromVersionId, MoveToVersionId=None, **kwargs
    ):
        if self.labels.pop(VersionStage) != RemoveFromVersionId:
            raise RuntimeError("stale label")
        if MoveToVersionId:
            self.labels["AWSPREVIOUS"] = RemoveFromVersionId
            self.labels[VersionStage] = MoveToVersionId


@patch.dict(os.environ, SECRET="test", OWNER="test")
class Tests(unittest.TestCase):
    def setUp(self):
        self.store = Store()
        self.now = dt.datetime.now(dt.timezone.utc)
        self.new = {
            "key_id": "key_new",
            "owner": "test",
            "api_key": "lv_live_" + "x" * 43,
            "expires_at": (self.now + 30 * r.DAY).isoformat(),
        }
        self.info = {
            "owner_id": "test",
            "auth_type": "api_key",
            "api_key": dict(
                kind="api_key",
                key_id="key_new",
                scopes=r.SCOPES,
                expires_at=self.new["expires_at"],
            ),
        }
        self.old = dict(
            key_id="key_old", name="CLI production journey old", status="active"
        )
        self.mint = Mock(return_value=self.new)
        self.calls = []
        ctx = patch.multiple(r, issue=self.mint, api=self.api)
        ctx.start()
        self.addCleanup(ctx.stop)

    def api(self, token, method, path, expected=200):
        self.calls.append((method, path))
        if path == "/v1/me":
            return self.info
        self.assertEqual(path, "/v1/api-keys/key_old")
        if method == "DELETE":
            self.old["status"] = "revoked"
        return self.old

    def prepare(self):
        return r.Rotation(self.store, self.now).handle({"action": "prepare"})

    def commit(self, version):
        return r.Rotation(self.store, self.now).handle(
            dict(action="commit", version=version)
        )

    def test_retry_then_promote(self):
        result = self.prepare()
        self.assertEqual(result, self.prepare())
        self.assertEqual(self.mint.call_count, 1)
        self.assertEqual(self.store.labels["AWSCURRENT"], "old")
        self.assertEqual(self.old["status"], "active")
        self.commit(result["version"])
        self.assertEqual(self.old["status"], "revoked")
        self.assertEqual(self.prepare()["status"], "healthy")
        self.assertEqual(self.mint.call_count, 1)

    def test_due_boundary(self):
        self.store.values["old"] = dict(self.new, key_id="key_old")
        self.store.values["old"]["expires_at"] = (self.now + 10 * r.DAY).isoformat()
        self.assertEqual(self.prepare()["status"], "pending")

    def test_wrong_version_or_owner_preserves_old_key(self):
        result = self.prepare()
        with self.assertRaises(RuntimeError):
            self.commit("wrong")
        self.info["owner_id"] = "wrong"
        with self.assertRaises(RuntimeError):
            self.commit(result["version"])
        self.assertEqual(self.store.labels["AWSCURRENT"], "old")
        self.assertEqual(self.old["status"], "active")

    def test_retry_after_promotion(self):
        result = self.prepare()
        with patch.object(r.Rotation, "retire", side_effect=TimeoutError):
            with self.assertRaises(TimeoutError):
                self.commit(result["version"])
        self.assertEqual(self.prepare()["status"], "complete")
        self.assertEqual(self.old["status"], "revoked")
        self.assertEqual(self.mint.call_count, 1)

    def test_ambiguous_mint(self):
        self.mint.side_effect = TimeoutError
        with self.assertRaises(TimeoutError):
            self.prepare()
        first = self.mint.call_args
        self.now += dt.timedelta(hours=12)
        with self.assertRaises(TimeoutError):
            self.prepare()
        self.assertEqual(first, self.mint.call_args)
        self.now += dt.timedelta(hours=12)
        with self.assertRaisesRegex(RuntimeError, "expired operation"):
            self.prepare()
        self.assertEqual(self.mint.call_count, 2)

    def test_scope_and_expiry(self):
        for k in ["scopes", "expires_at", "key_id", "kind"]:
            with patch.dict(
                self.info["api_key"],
                {k: "2031-01-01T00:00:00Z" if k == "expires_at" else "bad"},
            ):
                with self.assertRaises(RuntimeError):
                    self.prepare()
        self.assertEqual(self.store.labels["AWSCURRENT"], "old")

    def test_expired_predecessor_is_already_retired(self):
        self.old["status"] = "expired"
        self.commit(self.prepare()["version"])
        self.assertNotIn(("DELETE", "/v1/api-keys/key_old"), self.calls)
        self.assertEqual(self.prepare()["status"], "healthy")

    def test_unexpected_predecessor_blocks_before_promotion(self):
        self.old["name"] = "different key"
        with self.assertRaisesRegex(RuntimeError, "identity"):
            self.commit(self.prepare()["version"])
        self.assertEqual(self.store.labels["AWSCURRENT"], "old")

    def test_stale_candidate_is_not_reused(self):
        self.prepare()
        self.now += 21 * r.DAY
        with self.assertRaisesRegex(RuntimeError, "Stale candidate"):
            self.prepare()
        self.assertEqual(self.mint.call_count, 1)
