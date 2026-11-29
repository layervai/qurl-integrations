# 2026-11-29 · PR #2122 · FRP P-256 fallback keys

- **Owner:** production rollout coordinator
- **Source:** https://github.com/layervai/qurl-integrations/pull/2122 and https://github.com/layervai/frp/pull/51

Source pin: signed FRP v1.0.9, reviewed merge 5789522ede28549db7ef0bfcd0bf6d3063b06509.
The pin retains v1.0.8 default-off trusted forwarded-host support and the earlier XTCP policy fix.

- [ ] Land qurl-connector #165, publish its normal source release, and update this repository to that module version before merge. Both released module and root FRP replacements must match.
- [ ] Coordinate every merge-triggered build/deploy with the release owner. Preserve the current TLS configuration and existing release gates; stop any superseded rollout jobs you own before changing infrastructure.
- [ ] Publish the tested immutable artifacts through the normal workflow, qualify Sandbox admission/reconnect/close and original cleanup, then promote the exact approved production artifact in an owned window.
- [ ] Verify customer journeys, alarms, rollback custody, full workflow completion and original cleanup before closeout.
- [ ] Record the actual runtime dependency and generated-key path. This source update does not rotate stored or explicitly supplied RSA certificates/SSH keys. Do not claim their exposure is removed.

Delete this entry after these tasks are complete. No live release or stored-key rotation was performed by the source PR.
