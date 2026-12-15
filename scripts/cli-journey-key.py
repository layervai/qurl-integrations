"""Use a GitHub OIDC token only in the AWS CLI subprocess, including on Windows."""

import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import urllib.request


def require(ok, message):
    if not ok:
        raise RuntimeError(message)


def aws(*args):
    require(os.environ["GITHUB_REF"] == "refs/heads/main", "Expected trusted main")
    url = os.environ["ACTIONS_ID_TOKEN_REQUEST_URL"]
    request = urllib.request.Request(
        url + "&audience=sts.amazonaws.com",
        headers={
            "Authorization": "Bearer " + os.environ["ACTIONS_ID_TOKEN_REQUEST_TOKEN"]
        },
    )
    with urllib.request.urlopen(request, timeout=20) as response:
        token = json.load(response)["value"]
    with tempfile.TemporaryDirectory() as work:
        path = Path(work) / "identity"
        path.write_text(token, encoding="ascii")
        env = dict(
            os.environ,
            AWS_WEB_IDENTITY_TOKEN_FILE=str(path),
            AWS_ROLE_ARN=os.environ["JOURNEY_ROLE"],
            AWS_REGION="us-east-2",
            AWS_ROLE_SESSION_NAME="cli-" + os.environ["GITHUB_RUN_ID"],
            AWS_EC2_METADATA_DISABLED="true",
            AWS_PAGER="",
        )
        for key in (
            "AWS_ACCESS_KEY_ID",
            "AWS_SECRET_ACCESS_KEY",
            "AWS_SESSION_TOKEN",
            "AWS_PROFILE",
            "GH_TOKEN",
            "BOOTSTRAP_KEY",
            "ACTIONS_ID_TOKEN_REQUEST_TOKEN",
        ):
            env.pop(key, None)
        # Never log AWS response data. In particular no secret value in argv.
        result = subprocess.run(
            ["aws", *args, "--output", "json"], env=env, capture_output=True
        )
        if result.returncode:
            codes = re.findall(
                rb"\(([A-Za-z]+(?:Exception|Denied|Token))\)", result.stderr
            )
            raise RuntimeError(
                "AWS "
                + args[1]
                + " failed: "
                + (codes[0].decode() if codes else "check role and service")
            )
        return json.loads(result.stdout)


def output(name, value):
    with open(os.environ["GITHUB_OUTPUT"], "a", encoding="utf-8") as stream:
        print(name + "=" + value, file=stream)


def read():
    version = os.environ.get("ROTATION_VERSION", "")
    args = [
        "secretsmanager",
        "get-secret-value",
        "--secret-id",
        "qurl/cli-production/QURL_JOURNEY_API_KEY",
    ]
    if version:
        require(re.fullmatch("[0-9a-f]{64}", version), "Invalid version")
        args += ["--version-stage", "AWSPENDING", "--version-id", version]
    else:
        args += ["--version-stage", "AWSCURRENT"]
    key = json.loads(aws(*args)["SecretString"])
    if not version and set(key) == {"key_id"}:
        # Initial migration only. Never fall back on IAM or Secrets Manager errors.
        token = os.environ["BOOTSTRAP_KEY"]
    else:
        require(
            key["owner"] == os.environ["EXPECTED_OWNER"], "Unexpected production owner"
        )
        token = key["api_key"]
    require(re.fullmatch(r"lv_live_[A-Za-z0-9_-]{43}", token), "Invalid credential")
    print("::add-mask::" + token, flush=True)
    output("key", token)


def rotate(action):
    event = {"action": action}
    if action == "commit":
        version = os.environ["ROTATION_VERSION"]
        require(re.fullmatch("[0-9a-f]{64}", version), "Invalid version")
        event["version"] = version
    with tempfile.TemporaryDirectory() as work:
        response = Path(work) / "result"
        result = aws(
            "lambda",
            "invoke",
            "--function-name",
            "qurl-cli-journey-issuer",
            "--cli-binary-format",
            "raw-in-base64-out",
            "--cli-read-timeout",
            "180",
            "--payload",
            json.dumps(event),
            str(response),
        )
        require(
            "FunctionError" not in result, "Issuer failed. Inspect its CloudWatch logs."
        )
        data = json.loads(response.read_bytes())
    status = data["status"]
    require(
        status
        in (
            {"healthy", "pending", "complete"} if action == "prepare" else {"complete"}
        ),
        "Unexpected status",
    )
    if status == "pending":
        require(re.fullmatch("[0-9a-f]{64}", data["version"]), "Invalid candidate")
        output("version", data["version"])
    print(f"Production CI credential {status}. Expiry {data['expiry']}")


if __name__ == "__main__":
    if sys.argv[1] == "read":
        read()
    elif sys.argv[1] in ("prepare", "commit"):
        rotate(sys.argv[1])
    else:
        sys.exit("Expected read, prepare or commit")
