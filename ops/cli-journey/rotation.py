"""Production-only Lambda. No caller-supplied owner, scopes, expiry or token."""

import datetime as dt
import hashlib
import http.client
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile

import boto3

SCOPES = ["qurl:agent", "qurl:keys", "qurl:read", "qurl:resolve", "qurl:write"]
DAY = dt.timedelta(days=1)


def require(ok, message):
    if not ok:
        raise RuntimeError(message)


def api(token, method, path, expected=200):
    conn = http.client.HTTPSConnection("api.layerv.ai", timeout=12)
    try:
        conn.request(method, path, headers={"Authorization": "Bearer " + token})
        response = conn.getresponse()
        require(
            response.status == expected, f"{method} {path} returned {response.status}"
        )
        if expected == 200:
            return json.load(response)["data"]
    finally:
        conn.close()


def verify(key):
    token = key["api_key"]
    require(re.fullmatch(r"lv_live_[A-Za-z0-9_-]{43}", token), "Invalid API key format")
    data = api(token, "GET", "/v1/me")
    info = data["api_key"]
    require(
        data["owner_id"] == key["owner"] == os.environ["OWNER"]
        and info["kind"] == data["auth_type"] == "api_key"
        and info["key_id"] == key["key_id"]
        and sorted(info["scopes"]) == SCOPES
        and dt.datetime.fromisoformat(info["expires_at"])
        == dt.datetime.fromisoformat(key["expires_at"]),
        "CI identity mismatch",
    )


def issue(operation, started):
    # qurl-service replays the exact request for 24 hours. Never retry an
    # ambiguous write with a new operation or a different absolute expiry.
    expiry = (started + 30 * DAY).strftime("%Y-%m-%dT%H:%M:%SZ")
    with tempfile.TemporaryDirectory() as directory:
        output = Path(directory) / "key.json"
        request = dict(
            environment="prod",
            region="us-east-2",
            account=os.environ["ACCOUNT"],
            owner=os.environ["OWNER"],
            name="CLI production journey " + started.date().isoformat(),
            scopes=SCOPES,
            idempotency_key=operation,
            expires_at=expiry,
            output=str(output),
            execute=True,
        )
        result = subprocess.run(
            ["/var/task/provision"],
            input=json.dumps(request).encode(),
            stdout=subprocess.DEVNULL,
            stderr=subprocess.PIPE,
            timeout=65,
        )
        if result.returncode:
            reason = next(
                (
                    item
                    for item in [
                        "AccessDenied",
                        "TransactionCanceled",
                        "ResourceNotFound",
                        "canonical owner mismatch",
                        "custom AWS endpoints",
                    ]
                    if item.encode() in result.stderr
                ),
                "unclassified",
            )
            # Report only known operation/table names. Never forward raw CLI output.
            context = [
                name
                for name in (
                    "GetCallerIdentity",
                    "GetItem",
                    "TransactWriteItems",
                    "PutItem",
                    "ConditionCheckItem",
                    "UpdateItem",
                    "Query",
                    "qurl-customers",
                    "qurl-api-keys",
                    "qurl-apikey-idempotency",
                    "kms:Decrypt",
                    "kms:GenerateDataKey",
                    "explicit deny",
                )
                if name.encode() in result.stderr
            ]
            raise RuntimeError(
                f"Owner-admin provisioning failed ({result.returncode}, {reason}, {context})"
            )
        key = json.loads(output.read_bytes())
    return dict(
        expires_at=expiry,
        **{name: key[name] for name in ("key_id", "owner", "api_key")},
    )


class Rotation:
    def __init__(self, store, now):
        self.store = store
        self.now = now
        self.secret = os.environ["SECRET"]
        meta = store.describe_secret(SecretId=self.secret)
        self.stages = {
            stage: version
            for version, stages in meta["VersionIdsToStages"].items()
            for stage in stages
        }

    def read(self, stage):
        return json.loads(
            self.store.get_secret_value(SecretId=self.secret, VersionStage=stage)[
                "SecretString"
            ]
        )

    def remove(self, stage):
        if stage in self.stages:
            self.store.update_secret_version_stage(
                SecretId=self.secret,
                VersionStage=stage,
                RemoveFromVersionId=self.stages[stage],
            )

    @staticmethod
    def predecessor(current, previous):
        old_id = previous["key_id"]
        require(
            re.fullmatch(r"key_[a-zA-Z0-9_-]+", old_id) and old_id != current["key_id"],
            "Unexpected predecessor",
        )
        path = "/v1/api-keys/" + old_id
        token = current["api_key"]
        old = api(token, "GET", path)
        require(
            old["key_id"] == old_id
            and old["name"].startswith("CLI production journey "),
            "Unexpected predecessor identity",
        )
        require(
            old["status"] in {"active", "expired", "revoked"}, "Unexpected key status"
        )
        return path, old["status"]

    def retire(self, current):
        path, status = self.predecessor(current, self.read("AWSPREVIOUS"))
        if status == "active":
            token = current["api_key"]
            api(token, "DELETE", path, 204)
            require(
                api(token, "GET", path)["status"] in {"revoked", "expired"},
                "Retirement not confirmed",
            )

    def handle(self, event):
        live = self.stages["AWSCURRENT"]
        current = self.read("AWSCURRENT")
        pending = self.stages.get("AWSPENDING")
        if pending == live:
            # Recover a timeout between promotion, retirement and label removal.
            verify(current)
            self.retire(current)
            self.remove("INTENT")
            self.remove("AWSPENDING")
            return {"status": "complete", "expiry": current["expires_at"]}
        if event.get("action") == "commit":
            require(pending and event.get("version") == pending, "Candidate changed")
            candidate = self.read("AWSPENDING")
            verify(candidate)
            self.predecessor(candidate, current)
            self.store.update_secret_version_stage(
                SecretId=self.secret,
                VersionStage="AWSCURRENT",
                MoveToVersionId=pending,
                RemoveFromVersionId=live,
            )
            self.retire(candidate)
            self.remove("INTENT")
            self.remove("AWSPENDING")
            return {"status": "complete", "expiry": candidate["expires_at"]}
        require(event == {"action": "prepare"}, "Unknown operation")
        if not pending:
            if "api_key" in current:
                expiry = dt.datetime.fromisoformat(current["expires_at"])
                if expiry - self.now > 10 * DAY:
                    verify(current)
                    return {"status": "healthy", "expiry": current["expires_at"]}
            operation = hashlib.sha256(("cli-production:" + live).encode()).hexdigest()
            if "INTENT" in self.stages:
                intent = self.read("INTENT")
                require(intent["operation"] == operation, "Stale operation")
                started = dt.datetime.fromisoformat(intent["started"])
                require(
                    self.now - started < 23 * dt.timedelta(hours=1),
                    "Reconcile expired operation",
                )
            else:
                started = self.now
                self.store.put_secret_value(
                    SecretId=self.secret,
                    VersionStages=["INTENT"],
                    SecretString=json.dumps(
                        dict(operation=operation, started=started.isoformat())
                    ),
                )
            key = issue(operation, started)
            require(key["key_id"] != current["key_id"], "Reused current key")
            self.store.put_secret_value(
                SecretId=self.secret,
                ClientRequestToken=operation,
                VersionStages=["AWSPENDING"],
                SecretString=json.dumps(key, sort_keys=True),
            )
            pending = operation
        candidate = self.read("AWSPENDING")
        verify(candidate)
        require(
            dt.datetime.fromisoformat(candidate["expires_at"]) > self.now + 10 * DAY,
            "Stale candidate requires reconciliation",
        )
        return {
            "status": "pending",
            "version": pending,
            "expiry": candidate["expires_at"],
        }


def handler(event, context):
    return Rotation(
        boto3.client("secretsmanager"), dt.datetime.now(dt.timezone.utc)
    ).handle(event)
