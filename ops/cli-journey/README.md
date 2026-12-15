# Production CLI key renewal

GitHub Actions runs `cli-key-rotation.yml` every 12 hours on main.
The issuer checks the existing CI identity. Within ten days of expiry it stages
a 30-day replacement with the same five scopes. Releases continue to use
AWSCURRENT. Only an explicit public proof can select the pending version.
The reference is the signed v4.9.3 release and its original Sandbox run.
The proof downloads signed assets from the public release. It does not read
temporary artifacts from the original Sandbox run. Update the reference
together with its source SHA and gate if it loses support.

The renewal workflow checks all three platform results and cleanup before
it requests promotion. The issuer checks the candidate again, moves the
current label with a version precondition, then revokes the predecessor.
No scheduled run publishes a release. Sandbox credentials are separate.

## Operation

Run the workflow manually from main to retry. Inspect the run summary, the
linked production proof and the issuer log group on failure. Check the
version labels with Secrets Manager DescribeSecret. Do not print secret values.
An interrupted issue replays the same request for up to 23 hours. After that,
reconcile the owner inventory against the creation time before clearing an
unresolved INTENT. A failed proof keeps the pending candidate for retry.
If the candidate has ten days or less left, reconcile and revoke that exact
unpromoted key before removing its pending and intent labels. If AWSPENDING
equals AWSCURRENT, retry to finish predecessor retirement. Never clear the
current label. A healthy run skips issuance and production tests.

## Deployment

Only a production administrator deploys the CloudFormation stack. Review
changes to the pinned private qurl-service operator, its IAM role and the
issuer together. GitHub runners have neither deployment nor DynamoDB access.
Use `deploy.sh` with the production AWS profile, SERVICE set to the absolute
qurl-service checkout, BUCKET set to a private deployment bucket in us-east-2,
and PARAMETERS set to an absolute private file with a Parameters object
containing Owner and PreviousKeyId. The deployment script resolves the Control KMS key alias. The issuer can use
that key only through DynamoDB for the three specified tables. Keep these
bootstrap parameters unchanged
on upgrades. They identify the original CI owner and initial key ID.

Restrict the cli-key-rotation and cli-production GitHub environments to main.
Set CLI_JOURNEY_ROTATOR on cli-key-rotation and CLI_JOURNEY_READER on
cli-production to the Rotator and Reader stack outputs. Keep the existing
QURL_JOURNEY_OWNER_ID secret. The initial placeholder uses the legacy GitHub
key until the first successful promotion. Remove only the obsolete cli-production GitHub secret
after testing the current version. Thereafter the only production key store
is qurl/cli-production/QURL_JOURNEY_API_KEY in Secrets Manager.
