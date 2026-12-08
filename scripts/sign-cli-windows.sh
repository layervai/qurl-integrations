#!/usr/bin/env bash
set -euo pipefail

[[ "$1" == windows && "$2" == false ]] || exit 0

: "${AZURE_SIGNING_ENDPOINT:?Missing Azure signing endpoint}"
: "${AZURE_SIGNING_ACCOUNT:?Missing Azure signing account}"
: "${AZURE_SIGNING_PROFILE:?Missing Azure signing profile}"
: "${QURL_JSIGN_JAR:?Missing Jsign JAR}"

JSIGN_ACCESS_TOKEN=$(az account get-access-token --resource https://codesigning.azure.net --query accessToken --output tsv)
: "${JSIGN_ACCESS_TOKEN:?Missing Azure signing access token}"
export JSIGN_ACCESS_TOKEN

java -jar "$QURL_JSIGN_JAR" --storetype TRUSTEDSIGNING \
  --keystore "$AZURE_SIGNING_ENDPOINT" --storepass env:JSIGN_ACCESS_TOKEN \
  --alias "$AZURE_SIGNING_ACCOUNT/$AZURE_SIGNING_PROFILE" \
  --alg SHA-256 --tsmode RFC3161 --tsaurl http://timestamp.acs.microsoft.com "$3"
