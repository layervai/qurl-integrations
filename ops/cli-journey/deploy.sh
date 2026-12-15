#!/usr/bin/env bash
# Run as a production administrator from a reviewed checkout.
set -euo pipefail
umask 077
cd "$(dirname "$0")"
export AWS_REGION=us-east-2
: "${SERVICE:?path to private qurl-service checkout}" "${BUCKET:?private deployment bucket}" "${PARAMETERS:?private CloudFormation parameter JSON file}"
[[ $(aws sts get-caller-identity --query Account --output text) == 235500187906 ]]
build=$(mktemp -d)
trap 'python3 -c "import shutil,sys; shutil.rmtree(sys.argv[1])" "$build"' EXIT
cp rotation.py stack.yaml "$build/"
git -C "$SERVICE" archive c9f2ea33cf6a44396588f597bb460c271e2b3267 | tar -xf - -C "$build"
(
  cd "$build"
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -mod=readonly -o provision ./cmd/qurl-provision-api-key
  zip -q package.zip provision rotation.py
  aws cloudformation package --template-file stack.yaml --s3-bucket "$BUCKET" --s3-prefix cli-journey --output-template-file packaged.yaml
  key=$(aws kms describe-key --key-id alias/layerv-nhp-prod-control-authority-data --query KeyMetadata.Arn --output text)
  jq --arg key "$key" '.Parameters.ControlKey = $key' "$PARAMETERS" > parameters.json
  aws cloudformation deploy --template-file packaged.yaml --stack-name qurl-cli-journey --capabilities CAPABILITY_IAM --parameter-overrides file://parameters.json --no-fail-on-empty-changeset
)
aws cloudformation set-stack-policy --stack-name qurl-cli-journey --stack-policy-body file://protect.json
