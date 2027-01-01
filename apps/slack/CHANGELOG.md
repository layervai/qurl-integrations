# Changelog

## [0.6.12](https://github.com/layervai/qurl-integrations/compare/slack-v0.6.11...slack-v0.6.12) (2027-01-01)


### Bug Fixes

* **slack:** escape line breaks in request and interaction diagnostics ([#2293](https://github.com/layervai/qurl-integrations/issues/2293)) ([a88e255](https://github.com/layervai/qurl-integrations/commit/a88e2559811196e2c1d0dad99d73d3777ec9741b))

## [0.6.11](https://github.com/layervai/qurl-integrations/compare/slack-v0.6.10...slack-v0.6.11) (2027-01-01)


### Bug Fixes

* **slack:** escape errors and request IDs in operational logs ([#2282](https://github.com/layervai/qurl-integrations/issues/2282)) ([635a39d](https://github.com/layervai/qurl-integrations/commit/635a39d5b8c3db69b0d122d14ceeff4fd0f850ec))

## [0.6.10](https://github.com/layervai/qurl-integrations/compare/slack-v0.6.9...slack-v0.6.10) (2027-01-01)


### Bug Fixes

* **slack:** omit raw get arguments and escape lookup failures ([#2278](https://github.com/layervai/qurl-integrations/issues/2278)) ([2e0870d](https://github.com/layervai/qurl-integrations/commit/2e0870dd1cdda4da8a74c8e224454566023757f5))

## [0.6.9](https://github.com/layervai/qurl-integrations/compare/slack-v0.6.8...slack-v0.6.9) (2027-01-01)


### Bug Fixes

* **slack:** escape untrusted log fields and omit OAuth key prefixes ([#2274](https://github.com/layervai/qurl-integrations/issues/2274)) ([4f82f34](https://github.com/layervai/qurl-integrations/commit/4f82f34e6ed18ee3452f6f63cd614a0c6ffc8ff2))

## [0.6.8](https://github.com/layervai/qurl-integrations/compare/slack-v0.6.7...slack-v0.6.8) (2027-01-01)


### Bug Fixes

* **slack:** align the S3 website default with the promoted image ([#2270](https://github.com/layervai/qurl-integrations/issues/2270)) ([0a859b2](https://github.com/layervai/qurl-integrations/commit/0a859b2a17b3072dc88954a4b4e3d6f5b1449189))

## [0.6.7](https://github.com/layervai/qurl-integrations/compare/slack-v0.6.6...slack-v0.6.7) (2026-12-19)


### Bug Fixes

* **slack:** require hybrid TLS on managed API requests ([#2212](https://github.com/layervai/qurl-integrations/issues/2212)) ([9ca5439](https://github.com/layervai/qurl-integrations/commit/9ca5439ec4bdd2966d185640acffc5112517128f))

## [0.6.6](https://github.com/layervai/qurl-integrations/compare/slack-v0.6.5...slack-v0.6.6) (2026-12-15)


### Bug Fixes

* **cli:** use Connector v0.14.10 for ML-DSA certificate verification ([#2182](https://github.com/layervai/qurl-integrations/issues/2182)) ([a3d894b](https://github.com/layervai/qurl-integrations/commit/a3d894be05582ff1a13fe2ece9133ebd8677c94c))

## [0.6.5](https://github.com/layervai/qurl-integrations/compare/slack-v0.6.4...slack-v0.6.5) (2026-12-15)


### Bug Fixes

* **slack:** verify Grid ownership-transfer membership ([#1969](https://github.com/layervai/qurl-integrations/issues/1969)) ([934143f](https://github.com/layervai/qurl-integrations/commit/934143fda9b0aeb0cb22f5e9782a8a3a9aa643e4))

## [0.6.4](https://github.com/layervai/qurl-integrations/compare/slack-v0.6.3...slack-v0.6.4) (2026-12-13)


### Bug Fixes

* **slack:** fence policy access and cleanup by installation ([#1949](https://github.com/layervai/qurl-integrations/issues/1949)) ([cc0d23f](https://github.com/layervai/qurl-integrations/commit/cc0d23f3b33ea90668725c3dbf8f628252a282fe))

## [0.6.3](https://github.com/layervai/qurl-integrations/compare/slack-v0.6.2...slack-v0.6.3) (2026-12-12)


### Features

* **slack:** prepare sparse rate-counter index keys before cutover ([#1781](https://github.com/layervai/qurl-integrations/issues/1781)) ([46fd02c](https://github.com/layervai/qurl-integrations/commit/46fd02ce3412de4f38888c787453cc3d50df0a1b))


### Bug Fixes

* **deps:** update Go and net security patches ([face396](https://github.com/layervai/qurl-integrations/commit/face39675076e79e7ddc316922366d68bd62795a))
* remove concrete non-production hostname defaults ([#1829](https://github.com/layervai/qurl-integrations/issues/1829)) ([c98952e](https://github.com/layervai/qurl-integrations/commit/c98952e31bfbd4f04fcb22e40bed7ae4e7161dbc))
* **slack:** persist lifecycle cleanup before ACK and query indexed counters ([#1782](https://github.com/layervai/qurl-integrations/issues/1782)) ([4461b82](https://github.com/layervai/qurl-integrations/commit/4461b829a76d9690214b565f13048bfa0cdba7cb))
* **slack:** read and validate the HTTP listen port ([#1741](https://github.com/layervai/qurl-integrations/issues/1741)) ([b2f59c0](https://github.com/layervai/qurl-integrations/commit/b2f59c0769c9cd336c87482121302b29ccf012f4))
* **slack:** refuse confirmed group DM get links before mint ([#1868](https://github.com/layervai/qurl-integrations/issues/1868)) ([6ad5abc](https://github.com/layervai/qurl-integrations/commit/6ad5abcaa036e7e82e77d9de1ad24994e82e4c4e))
* **slack:** use the tested S3 connector image ([#2168](https://github.com/layervai/qurl-integrations/issues/2168)) ([b401587](https://github.com/layervai/qurl-integrations/commit/b4015877366e2fb39c1a9f8cfe4f283ad2f43c40))
* **slack:** validate commands and cancel abandoned requests ([#1681](https://github.com/layervai/qurl-integrations/issues/1681)) ([0c73cc6](https://github.com/layervai/qurl-integrations/commit/0c73cc6eae177d8866216dc35a45dc74b6696816))


### Performance Improvements

* **slack:** batch ephemeral agent-state purge deletes ([#1769](https://github.com/layervai/qurl-integrations/issues/1769)) ([091041b](https://github.com/layervai/qurl-integrations/commit/091041b8b12133624012a7db0e2b2a76d6b30626))

## [0.6.2](https://github.com/layervai/qurl-integrations/compare/slack-v0.6.1...slack-v0.6.2) (2026-11-23)


### Features

* **slack:** observe OAuth state write latency ([#1937](https://github.com/layervai/qurl-integrations/issues/1937)) ([cd42f09](https://github.com/layervai/qurl-integrations/commit/cd42f09543ebfb42944d5a33d0b469b1fb9fd96e))
* **slack:** render ECS EFS volume definitions ([#1902](https://github.com/layervai/qurl-integrations/issues/1902)) ([f3e5786](https://github.com/layervai/qurl-integrations/commit/f3e57868d1b7e2914df28b64e08dda96ea3d5144))
* **slack:** send a public name when creating resources ([#1993](https://github.com/layervai/qurl-integrations/issues/1993)) ([f00097a](https://github.com/layervai/qurl-integrations/commit/f00097a3be7efeac354a77f538a3250a0ab6fc2c))
* **slack:** share links with Default access rules and saved rules ([#2023](https://github.com/layervai/qurl-integrations/issues/2023)) ([d39a7fa](https://github.com/layervai/qurl-integrations/commit/d39a7fa9b3e3e3c9c8b450a66807111191a2e5e2))


### Bug Fixes

* **cli:** hide revoked resources from the default list ([#2017](https://github.com/layervai/qurl-integrations/issues/2017)) ([aa85e77](https://github.com/layervai/qurl-integrations/commit/aa85e7799c24475f2e9b5f92eb5d323ef6786981))
* **origins:** block caching of upstream error responses ([#1926](https://github.com/layervai/qurl-integrations/issues/1926)) ([dca03f0](https://github.com/layervai/qurl-integrations/commit/dca03f0e3a2df96f5fe669650b6cd1efa2581f3f))
* **origins:** verify S3 signing and reject ambiguous object keys ([#1956](https://github.com/layervai/qurl-integrations/issues/1956)) ([47ae387](https://github.com/layervai/qurl-integrations/commit/47ae3875503b3c964d4102e45dc63aac8a88772f))
* patch Go security and align sandbox fixtures ([#1611](https://github.com/layervai/qurl-integrations/issues/1611)) ([05ea8df](https://github.com/layervai/qurl-integrations/commit/05ea8df07d58362bdecf5260ca5981f4936e4622))
* **slack:** adopt the promoted S3 signing and cache image ([#2101](https://github.com/layervai/qurl-integrations/issues/2101)) ([9b5428c](https://github.com/layervai/qurl-integrations/commit/9b5428c2b548c345fd5039f2210a34d5f935b554))
* **slack:** adopt the public origin release check ([#2083](https://github.com/layervai/qurl-integrations/issues/2083)) ([19cd4b6](https://github.com/layervai/qurl-integrations/commit/19cd4b66da8ce2765c00a2557f1a2008b122abaf))
* **slack:** align client and operational contracts ([#1898](https://github.com/layervai/qurl-integrations/issues/1898)) ([2b35702](https://github.com/layervai/qurl-integrations/commit/2b3570268eed01e08dc2c1b79af8a4b2c18b1209))
* **slack:** deliver the CRID entry page for resources that require verified access ([#1979](https://github.com/layervai/qurl-integrations/issues/1979)) ([d163869](https://github.com/layervai/qurl-integrations/commit/d1638695ad57aed6f8315d22d3889daf35c55953))
* **slack:** expire disconnect confirmation cards ([#1943](https://github.com/layervai/qurl-integrations/issues/1943)) ([eb85639](https://github.com/layervai/qurl-integrations/commit/eb856390e66930428c387bb8afa71ce976aaca42))
* **slack:** preserve fresh ownership through stale purges ([#1925](https://github.com/layervai/qurl-integrations/issues/1925)) ([b54aa15](https://github.com/layervai/qurl-integrations/commit/b54aa15d802f61a531c9692ee20a4448a9b375a4))
* **slack:** preserve rate budgets across clock skew ([#1899](https://github.com/layervai/qurl-integrations/issues/1899)) ([aaa971c](https://github.com/layervai/qurl-integrations/commit/aaa971c1ad853ddafaaa90f9b055fd70c2f05509))
* **slack:** prevent concurrent setup key overwrites ([#1881](https://github.com/layervai/qurl-integrations/issues/1881)) ([5e5efdb](https://github.com/layervai/qurl-integrations/commit/5e5efdb1f0a48da477a8f8bf112511f69c8592ef))
* **slack:** rate limit app install OAuth routes ([#1934](https://github.com/layervai/qurl-integrations/issues/1934)) ([33557bf](https://github.com/layervai/qurl-integrations/commit/33557bfbf5d48634e349d1ca7896c761337edf50))
* **slack:** read bound metadata without catalog scans ([#2079](https://github.com/layervai/qurl-integrations/issues/2079)) ([63a2830](https://github.com/layervai/qurl-integrations/commit/63a28306eb8ea61c039a174828350651bd5ac3f6))
* **slack:** revoke resources despite failed metadata inspection ([#1908](https://github.com/layervai/qurl-integrations/issues/1908)) ([a933497](https://github.com/layervai/qurl-integrations/commit/a93349753a7e927861a651e21c17711ee3f6e4dd))
* **slack:** rotate S3 static connector default to promoted digest ([#2102](https://github.com/layervai/qurl-integrations/issues/2102)) ([5103522](https://github.com/layervai/qurl-integrations/commit/5103522cd2a2487bf4cad1f64be1010a1d9f0487))
* **slack:** standardize admin and owner log identifiers ([#1935](https://github.com/layervai/qurl-integrations/issues/1935)) ([b748ccf](https://github.com/layervai/qurl-integrations/commit/b748ccffd0b409c5c2bd4fd9307431853c7ef6d2))

## [0.6.1](https://github.com/layervai/qurl-integrations/compare/slack-v0.6.0...slack-v0.6.1) (2026-10-09)


### Bug Fixes

* **deps:** build the CLI and Slack images with Go 1.26.9 ([#1574](https://github.com/layervai/qurl-integrations/issues/1574)) ([56ca8ef](https://github.com/layervai/qurl-integrations/commit/56ca8efa35c15e0e229592525d73256afb13786f))

## [0.6.0](https://github.com/layervai/qurl-integrations/compare/slack-v0.5.1...slack-v0.6.0) (2026-09-28)


### ⚠ BREAKING CHANGES

* **slack:** confirm `/qurl uninstall` with a Block Kit dialog ([#1136](https://github.com/layervai/qurl-integrations/issues/1136))

### Features

* **cli:** preserve private file origins through offline conversion ([#1514](https://github.com/layervai/qurl-integrations/issues/1514)) ([096a0df](https://github.com/layervai/qurl-integrations/commit/096a0df6fea1575e298d2bacf1ca736d8d85c5f0))
* **slack:** add CRID-based qURL link sharing to bot ([#1490](https://github.com/layervai/qurl-integrations/issues/1490)) ([32e3984](https://github.com/layervai/qurl-integrations/commit/32e3984b4ac5541b6cb8c676dfac8e978df8789f))


### Bug Fixes

* **origins:** add explicit S3 credentials and request preflight ([#1230](https://github.com/layervai/qurl-integrations/issues/1230)) ([83d003b](https://github.com/layervai/qurl-integrations/commit/83d003bdb6a42bf3260048c51632c831ce2ad280))
* **shared:** decode GET /v1/resources/{id} detail envelope before Slack revoke ([#1440](https://github.com/layervai/qurl-integrations/issues/1440)) ([ef270e9](https://github.com/layervai/qurl-integrations/commit/ef270e9ffbab014061ef74642ae18aa4f4573f79))
* **slack:** bound response drains through the shared HTTP body reader ([#1140](https://github.com/layervai/qurl-integrations/issues/1140)) ([7a6c555](https://github.com/layervai/qurl-integrations/commit/7a6c5552cd7eefbfcccd1f8c38a68f0f071aa9ab))
* **slack:** carry sandbox Hub trust into Connector installs ([#1464](https://github.com/layervai/qurl-integrations/issues/1464)) ([1f412b5](https://github.com/layervai/qurl-integrations/commit/1f412b51104c0fa4d2cd50213311e3fd5b56e1ed))
* **slack:** confirm `/qurl uninstall` with a Block Kit dialog ([#1136](https://github.com/layervai/qurl-integrations/issues/1136)) ([b3cac91](https://github.com/layervai/qurl-integrations/commit/b3cac91bc8ca16e976dc5e69480e6c30cc856847))
* **slack:** make external binding recovery explicit ([#1415](https://github.com/layervai/qurl-integrations/issues/1415)) ([04517b4](https://github.com/layervai/qurl-integrations/commit/04517b4ff7f82d2e310150c1feee40753b350c2b))
* **slack:** preserve dependency alarm log contracts ([#1525](https://github.com/layervai/qurl-integrations/issues/1525)) ([4db0bc7](https://github.com/layervai/qurl-integrations/commit/4db0bc7b5fafe8ec80916d6a31d1e934d35d707b))

## [0.5.1](https://github.com/layervai/qurl-integrations/compare/slack-v0.5.0...slack-v0.5.1) (2026-09-11)


### Bug Fixes

* **slack:** explain connector protection quota failures ([#1422](https://github.com/layervai/qurl-integrations/issues/1422)) ([2babd69](https://github.com/layervai/qurl-integrations/commit/2babd69652a03fbcf324919d1b4278a6aadaa63b))
* **slack:** use CRID terminology in help and errors ([#1423](https://github.com/layervai/qurl-integrations/issues/1423)) ([5c6fe45](https://github.com/layervai/qurl-integrations/commit/5c6fe45201925e1e346f70c724ec41e47a2b7eed))

## [0.5.0](https://github.com/layervai/qurl-integrations/compare/slack-v0.4.0...slack-v0.5.0) (2026-09-02)


### ⚠ BREAKING CHANGES

* **cli:** rename the resolve command to share (hard cutover) ([#1323](https://github.com/layervai/qurl-integrations/issues/1323))

### Features

* **cli:** rename the resolve command to share (hard cutover) ([#1323](https://github.com/layervai/qurl-integrations/issues/1323)) ([ae6a567](https://github.com/layervai/qurl-integrations/commit/ae6a567a4828da75bf3332fae39d31fb908eaddb))


### Bug Fixes

* **slack:** mint agent-target enrollment tokens and emit v2 headless config ([#1321](https://github.com/layervai/qurl-integrations/issues/1321)) ([5170fb4](https://github.com/layervai/qurl-integrations/commit/5170fb453172ecec64a8f49a8944d1e23f9401f9))

## [0.4.0](https://github.com/layervai/qurl-integrations/compare/slack-v0.3.1...slack-v0.4.0) (2026-08-26)


### ⚠ BREAKING CHANGES

* **cli:** ship CRID lifecycle commands ([#1266](https://github.com/layervai/qurl-integrations/issues/1266))

### Features

* **cli:** ship CRID lifecycle commands ([#1266](https://github.com/layervai/qurl-integrations/issues/1266)) ([16916c9](https://github.com/layervai/qurl-integrations/commit/16916c94937b36a63a8022946d64e7ce47053016))

## [0.3.1](https://github.com/layervai/qurl-integrations/compare/slack-v0.3.0...slack-v0.3.1) (2026-08-20)


### Features

* **cli:** publish local apps with one command ([#1192](https://github.com/layervai/qurl-integrations/issues/1192)) ([46ec229](https://github.com/layervai/qurl-integrations/commit/46ec229b200f2afc089b449367ab404acacf2351))


### Bug Fixes

* **slack:** tell the admin what to shut down after a revoke ([#1229](https://github.com/layervai/qurl-integrations/issues/1229)) ([653a40e](https://github.com/layervai/qurl-integrations/commit/653a40ef9192474e97b08330925ac88bf7143be6))

## [0.3.0](https://github.com/layervai/qurl-integrations/compare/slack-v0.2.0...slack-v0.3.0) (2026-08-19)


### ⚠ BREAKING CHANGES

* **slack:** keep the Slack bot token on `/qurl uninstall` ([#1133](https://github.com/layervai/qurl-integrations/issues/1133))

### Bug Fixes

* **shared:** stop sending undeclared fields on the qURL mint bodies ([#1144](https://github.com/layervai/qurl-integrations/issues/1144)) ([4c32536](https://github.com/layervai/qurl-integrations/commit/4c32536cb4e586f0d5c4989236a4bec1671916df))
* **slack:** keep the Slack bot token on `/qurl uninstall` ([#1133](https://github.com/layervai/qurl-integrations/issues/1133)) ([2f2fba9](https://github.com/layervai/qurl-integrations/commit/2f2fba909be77dac31219dc5663b6b43300c8ed7))
* **slack:** let --rotate replace a key on rows with no stored key_id ([#1119](https://github.com/layervai/qurl-integrations/issues/1119)) ([2a73d4e](https://github.com/layervai/qurl-integrations/commit/2a73d4e78a6d757f6ed79062c8961062cf956956))

## [0.2.0](https://github.com/layervai/qurl-integrations/compare/slack-v0.1.0...slack-v0.2.0) (2026-08-18)


### ⚠ BREAKING CHANGES

* **slack:** recognize Connector-disabled minting ([#939](https://github.com/layervai/qurl-integrations/issues/939))
* **slack:** require explicit connector image fallback ([#746](https://github.com/layervai/qurl-integrations/issues/746))

### Features

* **edge-extension:** add qURL Gmail Edge extension for compose uploads ([#909](https://github.com/layervai/qurl-integrations/issues/909)) ([e19e84e](https://github.com/layervai/qurl-integrations/commit/e19e84e6dcd5ea6e4c95d689a544d156e71abdf4))
* **slack:** ack-then-async slash commands with idempotency ([#158](https://github.com/layervai/qurl-integrations/issues/158)) ([a9cad40](https://github.com/layervai/qurl-integrations/commit/a9cad40e23eb55e5bd20dc3497c07ba6ba253042))
* **slack:** add /qurl feedback command (modal → internal channel) ([#594](https://github.com/layervai/qurl-integrations/issues/594)) ([6305e4e](https://github.com/layervai/qurl-integrations/commit/6305e4ea6ced3691140754a4fe3dd83dc6b5a5ee))
* **slack:** add /qurl setalias and /qurl unsetalias verbs (rewrite of [#230](https://github.com/layervai/qurl-integrations/issues/230) for net/http) ([#347](https://github.com/layervai/qurl-integrations/issues/347)) ([61cef42](https://github.com/layervai/qurl-integrations/commit/61cef427fbde5b759f1ef4f6ecf9a092f6baafaa))
* **slack:** add AI-use disclosure, onboarding nudges, and actionable errors ([#819](https://github.com/layervai/qurl-integrations/issues/819)) ([d68a53e](https://github.com/layervai/qurl-integrations/commit/d68a53e3344795a3b5bb6874120a8f4fd9f7a318))
* **slack:** add App Home review surface for agent actions ([#664](https://github.com/layervai/qurl-integrations/issues/664)) ([#702](https://github.com/layervai/qurl-integrations/issues/702)) ([7cbd9a3](https://github.com/layervai/qurl-integrations/commit/7cbd9a3b14374a042b56b6376b2df84cecfa0bda))
* **slack:** add App Home support link ([#958](https://github.com/layervai/qurl-integrations/issues/958)) ([130f693](https://github.com/layervai/qurl-integrations/commit/130f69301239f9c9451759810748ef02f82524b4))
* **slack:** add bootstrap DM smoke helper ([#780](https://github.com/layervai/qurl-integrations/issues/780)) ([3cd8a76](https://github.com/layervai/qurl-integrations/commit/3cd8a7655b17778641c8b5711af6174dcb490d2e)), closes [#762](https://github.com/layervai/qurl-integrations/issues/762)
* **slack:** add explicit workspace key rotation ([#791](https://github.com/layervai/qurl-integrations/issues/791)) ([c9553d0](https://github.com/layervai/qurl-integrations/commit/c9553d03f6b8c959cca845ea0882b9206644ecbc)), closes [#609](https://github.com/layervai/qurl-integrations/issues/609)
* **slack:** add in-bot qURL rate limit ([#843](https://github.com/layervai/qurl-integrations/issues/843)) ([131eb7b](https://github.com/layervai/qurl-integrations/commit/131eb7bdd24205db937b40c4667045805e9c1160))
* **slack:** add install OAuth for guided tunnel setup ([#533](https://github.com/layervai/qurl-integrations/issues/533)) ([9fb9649](https://github.com/layervai/qurl-integrations/commit/9fb9649324776704d888c939ac689b17f647d2d7))
* **slack:** add live markdown renderer validation ([#772](https://github.com/layervai/qurl-integrations/issues/772)) ([60a5762](https://github.com/layervai/qurl-integrations/commit/60a57629beba6cb5a27787dc76fe530b7c7b735b))
* **slack:** add once:true flag on /qurl get for one-time-use links ([#481](https://github.com/layervai/qurl-integrations/issues/481)) ([0f3fa6d](https://github.com/layervai/qurl-integrations/commit/0f3fa6de9a8bfc61a201dc95eee668e6550dca14))
* **slack:** add per-row "Create qURL" button to /qurl list ([#551](https://github.com/layervai/qurl-integrations/issues/551)) ([0f222a5](https://github.com/layervai/qurl-integrations/commit/0f222a59eb2f8dc6616f2128dc6fb9e8f9a478b0))
* **slack:** add qurl uninstall command ([#786](https://github.com/layervai/qurl-integrations/issues/786)) ([d537b85](https://github.com/layervai/qurl-integrations/commit/d537b85b8cdbdfb3ae2a359c8983ddbd2fa2e44e)), closes [#268](https://github.com/layervai/qurl-integrations/issues/268)
* **slack:** add Secure Access Agent conversation-mode core ([#648](https://github.com/layervai/qurl-integrations/issues/648)) ([ca18821](https://github.com/layervai/qurl-integrations/commit/ca18821446acd9bf3d23036e39355dc48a2e2c5f))
* **slack:** add set/unset-display-name admin verbs for tunnels ([#560](https://github.com/layervai/qurl-integrations/issues/560)) ([4d2d864](https://github.com/layervai/qurl-integrations/commit/4d2d864e413c1b19e9cd9c07196c72a92219565b))
* **slack:** add setup email code flow ([#567](https://github.com/layervai/qurl-integrations/issues/567)) ([5685766](https://github.com/layervai/qurl-integrations/commit/5685766ece1af5a6755e03dbb58f005a0a7bcc67))
* **slack:** add tunnel install flow ([#505](https://github.com/layervai/qurl-integrations/issues/505)) ([865a7c0](https://github.com/layervai/qurl-integrations/commit/865a7c041997a4e3a5d934b69b2851e8efa4fec4))
* **slack:** add workspace ownership transfer ([#860](https://github.com/layervai/qurl-integrations/issues/860)) ([277546b](https://github.com/layervai/qurl-integrations/commit/277546b3d12fe13b5a2b8695314b904bcfbe219c)), closes [#539](https://github.com/layervai/qurl-integrations/issues/539)
* **slack:** admin Edit button + edit modal on /qurl list ([#566](https://github.com/layervai/qurl-integrations/issues/566)) ([885cc41](https://github.com/layervai/qurl-integrations/commit/885cc416e86b847d7c71e1466124f13b6c75234b))
* **slack:** agent "working on it" reaction ack on the Events path ([#683](https://github.com/layervai/qurl-integrations/issues/683)) ([6a57fd2](https://github.com/layervai/qurl-integrations/commit/6a57fd24c3c8da14933984c24a3d6b3ddf514f4c))
* **slack:** answer follow-up replies in agent channel threads (flag-gated) ([#711](https://github.com/layervai/qurl-integrations/issues/711)) ([df41994](https://github.com/layervai/qurl-integrations/commit/df41994d28534fb04933874a545da9d34350adc0))
* **slack:** assistant-container first-run prompts + title ([#665](https://github.com/layervai/qurl-integrations/issues/665)) ([#691](https://github.com/layervai/qurl-integrations/issues/691)) ([dce342b](https://github.com/layervai/qurl-integrations/commit/dce342bf9fc7eb739fc76e4a66a67db6810b6386))
* **slack:** assistant-pane thinking status on agent turns ([#665](https://github.com/layervai/qurl-integrations/issues/665)) ([#694](https://github.com/layervai/qurl-integrations/issues/694)) ([63876d5](https://github.com/layervai/qurl-integrations/commit/63876d5950863f9f51a61d597ce6dd6a9c103d08))
* **slack:** bind workspace setup through qURL ([#703](https://github.com/layervai/qurl-integrations/issues/703)) ([7a5e5fd](https://github.com/layervai/qurl-integrations/commit/7a5e5fd3e8484b5b850b413f6fdb9b1146d84c71))
* **slack:** cascade-delete all workspace data on app uninstall / token revoke ([#820](https://github.com/layervai/qurl-integrations/issues/820)) ([41dd631](https://github.com/layervai/qurl-integrations/commit/41dd6318214a5d16bde21bf12e75014340406c65))
* **slack:** channel-aware assistant-pane starter prompts ([#665](https://github.com/layervai/qurl-integrations/issues/665)) ([#699](https://github.com/layervai/qurl-integrations/issues/699)) ([472708b](https://github.com/layervai/qurl-integrations/commit/472708b2731159163980f245b22a251c6388a456))
* **slack:** channel-scope /qurl list & get; add expose-to-channels Edit field ([#589](https://github.com/layervai/qurl-integrations/issues/589)) ([229b45f](https://github.com/layervai/qurl-integrations/commit/229b45fe300222031b50550d487c10d949686920))
* **slack:** collapse /qurl setup + admin claim — installer becomes seed admin ([#482](https://github.com/layervai/qurl-integrations/issues/482)) ([ba130bf](https://github.com/layervai/qurl-integrations/commit/ba130bf7a09d73fdff930f295d648100ded57f98))
* **slack:** consolidate /qurl create into /qurl get, fix alias resolution, rewrite user-facing copy ([#447](https://github.com/layervai/qurl-integrations/issues/447)) ([ed86775](https://github.com/layervai/qurl-integrations/commit/ed86775f161c1e1d3e6592257e23b57a8033765f))
* **slack:** conversation-mode confirm flow — propose → Approve → execute (PR4a) ([#667](https://github.com/layervai/qurl-integrations/issues/667)) ([81aebf4](https://github.com/layervai/qurl-integrations/commit/81aebf40a8f65351b5cc6a1a7178cd4d40e4a042))
* **slack:** conversation-mode Events surface (read-only, dark) ([#650](https://github.com/layervai/qurl-integrations/issues/650)) ([e1b8e72](https://github.com/layervai/qurl-integrations/commit/e1b8e727fa0e243962050d67b919fe1f129669c1))
* **slack:** customer-facing docs + rename "bot" to "Secure Access Agent" ([#615](https://github.com/layervai/qurl-integrations/issues/615)) ([0fc3555](https://github.com/layervai/qurl-integrations/commit/0fc35555212f727746aff373ca0d62705bddf095))
* **slack:** detect cross-account repoint and route to operator transfer ([#807](https://github.com/layervai/qurl-integrations/issues/807)) ([d2cd3c2](https://github.com/layervai/qurl-integrations/commit/d2cd3c246ba67da76d37c8f3178ed76839b12f2d))
* **slack:** emit structured qurl-service auth audits ([#925](https://github.com/layervai/qurl-integrations/issues/925)) ([35998f5](https://github.com/layervai/qurl-integrations/commit/35998f50b0d13e9f89444ecb832679b4ce9ede88))
* **slack:** enforce asker-only on conversation-mode get (resolves the get-authz gate) ([#676](https://github.com/layervai/qurl-integrations/issues/676)) ([7c10365](https://github.com/layervai/qurl-integrations/commit/7c10365e87dc0c1b11adf22277726fa5d373bc7b))
* **slack:** extend confirm flow to protect-url + protect-connector (PR4c) ([#673](https://github.com/layervai/qurl-integrations/issues/673)) ([65cf483](https://github.com/layervai/qurl-integrations/commit/65cf4837fff12530b2f3c46b093ac497c06390ef))
* **slack:** extend confirm flow to set-alias / unset-alias (PR4b) ([#668](https://github.com/layervai/qurl-integrations/issues/668)) ([b86191f](https://github.com/layervai/qurl-integrations/commit/b86191faeb086aec09563db62dde4ae628cca682))
* **slack:** flatten /qurl-admin verbs, resource-scoped revoke + list Revoke button ([#602](https://github.com/layervai/qurl-integrations/issues/602)) ([68a7085](https://github.com/layervai/qurl-integrations/commit/68a7085d1f6d9be2441305dbbb5f6d383c95ece2))
* **slack:** guide tunnel install by target environment ([#513](https://github.com/layervai/qurl-integrations/issues/513)) ([dd4278a](https://github.com/layervai/qurl-integrations/commit/dd4278a14ac5c718659dc6dd18be1ead5acdf0bd))
* **slack:** harden the Secure Access Agent system prompt ([#658](https://github.com/layervai/qurl-integrations/issues/658)) ([4768572](https://github.com/layervai/qurl-integrations/commit/47685724b697c62c0578c790ab8cd419be9ccc09))
* **slack:** isolate channel follow-up firehose to a separate admission pool ([#718](https://github.com/layervai/qurl-integrations/issues/718)) ([1c36b03](https://github.com/layervai/qurl-integrations/commit/1c36b03effd1f791f3265df820e6be43a834336c))
* **slack:** list tunnels only with slug tokens; /qurl get one-time by default ([#530](https://github.com/layervai/qurl-integrations/issues/530)) ([f676f03](https://github.com/layervai/qurl-integrations/commit/f676f032fdce284e6ecbaf063e0f1e8cf9112584))
* **slack:** membership-gated assistant-pane read scope ([#665](https://github.com/layervai/qurl-integrations/issues/665)) ([#698](https://github.com/layervai/qurl-integrations/issues/698)) ([a9a5faf](https://github.com/layervai/qurl-integrations/commit/a9a5faf65b992ebe1f989e38f0f1665255f08827))
* **slack:** observe the history upload contract instead of assuming it ([#1111](https://github.com/layervai/qurl-integrations/issues/1111)) ([2293fd6](https://github.com/layervai/qurl-integrations/commit/2293fd65cc56fc80536e71252f927954b6b7503f))
* **slack:** on-behalf attribution footer on executed agent confirm cards ([#662](https://github.com/layervai/qurl-integrations/issues/662)) ([#688](https://github.com/layervai/qurl-integrations/issues/688)) ([071be54](https://github.com/layervai/qurl-integrations/commit/071be54a825a7fd60b1d5ca486e5c6962cda2165))
* **slack:** owner-only /setup gate + workspace owner = Slack user, not Auth0 sub ([#510](https://github.com/layervai/qurl-integrations/issues/510)) ([4edb604](https://github.com/layervai/qurl-integrations/commit/4edb6041dde0fb9d16c69ba2eb5d34941be9dbcf))
* **slack:** parser + idempotency helper + views ([#228](https://github.com/layervai/qurl-integrations/issues/228)) ([dfb2879](https://github.com/layervai/qurl-integrations/commit/dfb2879b46c8170901724b221491d7f0bc7c2dd8))
* **slack:** per-user and per-team agent-turn rate limits ([#680](https://github.com/layervai/qurl-integrations/issues/680)) ([657d1c9](https://github.com/layervai/qurl-integrations/commit/657d1c953784f2384d881d49bc35ad37fbf81768))
* **slack:** per-workspace conversation-mode toggle ([#677](https://github.com/layervai/qurl-integrations/issues/677)) ([e0fa038](https://github.com/layervai/qurl-integrations/commit/e0fa038200b64819293e89463a0abc74d960980f))
* **slack:** per-workspace OAuth — DDBProvider + /oauth/qurl/{start,callback} ([#254](https://github.com/layervai/qurl-integrations/issues/254)) ([14693eb](https://github.com/layervai/qurl-integrations/commit/14693eba625c7f04f4b64fe88c43ee2e404ba151))
* **slack:** persist assistant-pane context channel ([#665](https://github.com/layervai/qurl-integrations/issues/665)) ([#695](https://github.com/layervai/qurl-integrations/issues/695)) ([416840d](https://github.com/layervai/qurl-integrations/commit/416840d1e966c2fc84209aa18e43d6874a78b45e))
* **slack:** polish /qurl list layout (header, bold rows, primary Create) ([#584](https://github.com/layervai/qurl-integrations/issues/584)) ([8bf35ed](https://github.com/layervai/qurl-integrations/commit/8bf35ed8b3ac7aeecb4680c721bcff6778f907f2))
* **slack:** qurl get + aliases + admin claim with async response_url ([#233](https://github.com/layervai/qurl-integrations/issues/233)) ([0880fb3](https://github.com/layervai/qurl-integrations/commit/0880fb3f037882c8ac5a406f2c522fdaecef97be))
* **slack:** refactor /qurl list to resources, add $r_* fallback in /qurl get ([#234](https://github.com/layervai/qurl-integrations/issues/234)) ([f7b0457](https://github.com/layervai/qurl-integrations/commit/f7b04575ef0da5498e064ea01824774c5cf8ce50))
* **slack:** rename "tunnel" → "qURL Connector" in user-facing copy ([#601](https://github.com/layervai/qurl-integrations/issues/601)) ([cea62e7](https://github.com/layervai/qurl-integrations/commit/cea62e707708e49492228283088296c40d41af15))
* **slack:** render minted qURL as an "Enter Portal" button ([#921](https://github.com/layervai/qurl-integrations/issues/921)) ([f3fd25f](https://github.com/layervai/qurl-integrations/commit/f3fd25ff5b574b5782efe1c63618c65cab390f2e))
* **slack:** render tunnel install snippets as copyable rich_text blocks ([#565](https://github.com/layervai/qurl-integrations/issues/565)) ([0f62059](https://github.com/layervai/qurl-integrations/commit/0f620597e8bae11d60e2c24e0729379488871745))
* **slack:** require email for setup ([#568](https://github.com/layervai/qurl-integrations/issues/568)) ([75a6fd4](https://github.com/layervai/qurl-integrations/commit/75a6fd4140c55911471f98395edd330a95f12a48))
* **slack:** resolve channel names for the agent system prompt ([#659](https://github.com/layervai/qurl-integrations/issues/659)) ([#689](https://github.com/layervai/qurl-integrations/issues/689)) ([40be08f](https://github.com/layervai/qurl-integrations/commit/40be08fba1db11f5ab0803b194d21cdd97e31efd))
* **slack:** revoke upstream qURL API key on /qurl uninstall ([#792](https://github.com/layervai/qurl-integrations/issues/792)) ([#803](https://github.com/layervai/qurl-integrations/issues/803)) ([36253e5](https://github.com/layervai/qurl-integrations/commit/36253e55a51e2ada0bab3492187a04675689819e))
* **slack:** scope-cut admin surface to claim/revoke/add/remove/list (v1 beta) ([#231](https://github.com/layervai/qurl-integrations/issues/231)) ([2723dae](https://github.com/layervai/qurl-integrations/commit/2723daebc426cd805fcca2e953d5a58dc0a0096b))
* **slack:** set link/session/max-session limits on tunnel qURL mints ([#561](https://github.com/layervai/qurl-integrations/issues/561)) ([30ea17b](https://github.com/layervai/qurl-integrations/commit/30ea17bfa4b277d47ef14abd5f30a9b5e02b3ed8))
* **slack:** ship production-ready S3 website Connector setup ([#981](https://github.com/layervai/qurl-integrations/issues/981)) ([248e434](https://github.com/layervai/qurl-integrations/commit/248e434c1f3a0c3f9bbf03b87f8d76143ef84e0d))
* **slack:** show slug column in /qurl list resources (closes Phase 3) ([#511](https://github.com/layervai/qurl-integrations/issues/511)) ([c92f4c8](https://github.com/layervai/qurl-integrations/commit/c92f4c8796cabb64c5507160e38421860ebdd1e0))
* **slack:** split admin verbs into a /qurl-admin slash command ([#538](https://github.com/layervai/qurl-integrations/issues/538)) ([8d21acc](https://github.com/layervai/qurl-integrations/commit/8d21accf1b82ce8ffab814cf5d937939cbf10b8a))
* **slack:** statecrawl — channel_policies reconciler for [#654](https://github.com/layervai/qurl-integrations/issues/654)/[#669](https://github.com/layervai/qurl-integrations/issues/669) orphaned aliases ([#675](https://github.com/layervai/qurl-integrations/issues/675)) ([d27b3da](https://github.com/layervai/qurl-integrations/commit/d27b3da91745937fc4334849493cbfeed1e574a8))
* **slack:** store workspace bot tokens for guided installs ([#529](https://github.com/layervai/qurl-integrations/issues/529)) ([09726e2](https://github.com/layervai/qurl-integrations/commit/09726e2777214f97088989ef4faa38223190ef37))
* **slack:** stream agent replies in channel mentions ([#736](https://github.com/layervai/qurl-integrations/issues/736)) ([2bb0d5e](https://github.com/layervai/qurl-integrations/commit/2bb0d5ef69e5c4c7ad7e16d1840c254a63f7aee8)), closes [#706](https://github.com/layervai/qurl-integrations/issues/706)
* **slack:** stream the agent reply into the assistant pane natively ([#707](https://github.com/layervai/qurl-integrations/issues/707)) ([a35d019](https://github.com/layervai/qurl-integrations/commit/a35d0194a11ef372f5db814966235f05c72e599e))
* **slack:** summarize websites for protected resource alias lookups ([#960](https://github.com/layervai/qurl-integrations/issues/960)) ([b2e04bd](https://github.com/layervai/qurl-integrations/commit/b2e04bd7aaffc9dcdfafb505efd39cee9f4a6dc0))
* **slack:** token-stream the agent reply in the loop core ([#663](https://github.com/layervai/qurl-integrations/issues/663)) ([#700](https://github.com/layervai/qurl-integrations/issues/700)) ([1f9c41f](https://github.com/layervai/qurl-integrations/commit/1f9c41f91734c73e4cc27aac3893d5d7adbdb5c3))
* **slack:** tunnels-only /qurl get & set-alias (drop URL forms), list aliases, help reorg ([#536](https://github.com/layervai/qurl-integrations/issues/536)) ([98e8dbd](https://github.com/layervai/qurl-integrations/commit/98e8dbd87db69bf5b351300054d4ad8b162d4064))
* **slack:** wire AliasStore so /qurl setalias and /qurl unsetalias actually work ([#431](https://github.com/layervai/qurl-integrations/issues/431)) ([bf50961](https://github.com/layervai/qurl-integrations/commit/bf5096167c50dbb6f10a31a3ac980fc03dd3a484))
* **slack:** wire confirm-flow seams (PostMessageBlocks + AgentConfirmEnabled), dark-by-default ([#674](https://github.com/layervai/qurl-integrations/issues/674)) ([7eb66f1](https://github.com/layervai/qurl-integrations/commit/7eb66f1584e93be81baefa5de57e95e5f78a6aa7))
* **slack:** wire conversation-mode read-only surface (dark-by-default) ([#670](https://github.com/layervai/qurl-integrations/issues/670)) ([597b8e4](https://github.com/layervai/qurl-integrations/commit/597b8e4767b8600ed909d17cffaadcca95553c04))


### Bug Fixes

* **ci:** validate the merge result, not one push's diff ([#1042](https://github.com/layervai/qurl-integrations/issues/1042)) ([ec7173e](https://github.com/layervai/qurl-integrations/commit/ec7173ef2f0d6900b5694098bb5682ab23571b02)), closes [#1022](https://github.com/layervai/qurl-integrations/issues/1022)
* **shared:** redact hash-family keys in Slack logs ([#753](https://github.com/layervai/qurl-integrations/issues/753)) ([cc1c99e](https://github.com/layervai/qurl-integrations/commit/cc1c99e0f7737b72ac9732fc963dfacf92fb63e1)), closes [#225](https://github.com/layervai/qurl-integrations/issues/225)
* **slack,shared:** mint-by-resource_id calls /v1/resources/{id}/qurls ([#454](https://github.com/layervai/qurl-integrations/issues/454)) ([270ef1a](https://github.com/layervai/qurl-integrations/commit/270ef1ac6a3bb3c0b511e8812f0bf332cd0f67a3))
* **slack:** accept $-prefixed id on display-name verbs; richer bare-verb hints ([#564](https://github.com/layervai/qurl-integrations/issues/564)) ([5934ae2](https://github.com/layervai/qurl-integrations/commit/5934ae2ad7daf7eca59a0b97264fd4edf8a2e279))
* **slack:** accept dollar-prefixed tunnel install slugs ([#509](https://github.com/layervai/qurl-integrations/issues/509)) ([c0f6d06](https://github.com/layervai/qurl-integrations/commit/c0f6d0671c75b3a7ccdc1b259693fc0feba0f707))
* **slack:** actionable error when /qurl setup hits the API-key limit ([#542](https://github.com/layervai/qurl-integrations/issues/542)) ([7c00ba2](https://github.com/layervai/qurl-integrations/commit/7c00ba281f4fcced2386f7613516226a4f3f5f36))
* **slack:** add agent ack reaction asynchronously ([#740](https://github.com/layervai/qurl-integrations/issues/740)) ([2801d39](https://github.com/layervai/qurl-integrations/commit/2801d39dbe0830e0e0c642ac8931fd110a0d07cf)), closes [#684](https://github.com/layervai/qurl-integrations/issues/684) [#756](https://github.com/layervai/qurl-integrations/issues/756)
* **slack:** add agent scope to workspace credentials ([#1011](https://github.com/layervai/qurl-integrations/issues/1011)) ([5845245](https://github.com/layervai/qurl-integrations/commit/58452458cab976b78e0198646402d118c82f8091))
* **slack:** add OAuth nonce and PKCE ([#856](https://github.com/layervai/qurl-integrations/issues/856)) ([b44cca7](https://github.com/layervai/qurl-integrations/commit/b44cca73806b30eaa85fc76f8e221d52e5f1d334))
* **slack:** alias the reserved word `ttl` in the agent rate-limit counter ([#722](https://github.com/layervai/qurl-integrations/issues/722)) ([13ee1ab](https://github.com/layervai/qurl-integrations/commit/13ee1ab55d7fdcd47e28ed72f33a0d8eb105aeb9))
* **slack:** aliases (not "shortcuts"), clearer slug/alias in list & aliases, self-heal legacy /qurl setup owner rows ([#550](https://github.com/layervai/qurl-integrations/issues/550)) ([55aa043](https://github.com/layervai/qurl-integrations/commit/55aa043a81d4e854ad3ed03e9aa01c06aa925c3c))
* **slack:** align tunnel install output with client id ([#574](https://github.com/layervai/qurl-integrations/issues/574)) ([46f85d3](https://github.com/layervai/qurl-integrations/commit/46f85d34013432529d4e3d92c5d37f085717e26d))
* **slack:** align URL resource list actions and protect flow ([#613](https://github.com/layervai/qurl-integrations/issues/613)) ([9903bb7](https://github.com/layervai/qurl-integrations/commit/9903bb7267e7335c5694f4fa26b2ba401339b5b4))
* **slack:** audit agent connector installs ([#742](https://github.com/layervai/qurl-integrations/issues/742)) ([503ada8](https://github.com/layervai/qurl-integrations/commit/503ada891ea3c307a91565493fefab62c072b912)), closes [#701](https://github.com/layervai/qurl-integrations/issues/701)
* **slack:** bound agent get links in group DMs ([#732](https://github.com/layervai/qurl-integrations/issues/732)) ([4638595](https://github.com/layervai/qurl-integrations/commit/4638595115d78667e8ffa526c621dd1170713ae3))
* **slack:** cap repeated unsupported-media replies ([#1045](https://github.com/layervai/qurl-integrations/issues/1045)) ([70d38f4](https://github.com/layervai/qurl-integrations/commit/70d38f46065d8af0a626dab3aebc3d75bd46b5b5))
* **slack:** carry the attachment signal into rebuilt agent history ([#1069](https://github.com/layervai/qurl-integrations/issues/1069)) ([6e1d7f1](https://github.com/layervai/qurl-integrations/commit/6e1d7f19b3acc65acebcbc3eaafaad749227824d))
* **slack:** clean up revoke confirm dialog and group admin help by section ([#604](https://github.com/layervai/qurl-integrations/issues/604)) ([d068be4](https://github.com/layervai/qurl-integrations/commit/d068be44001848bad8ff605e85fb2b55bc4211a2))
* **slack:** clear agent thinking status ([#986](https://github.com/layervai/qurl-integrations/issues/986)) ([ddbe78a](https://github.com/layervai/qurl-integrations/commit/ddbe78a547b23450b1ec46fab48144d55644454a))
* **slack:** close unmetered cold-channel slug-probe surface in /qurl get ([#643](https://github.com/layervai/qurl-integrations/issues/643)) ([b94296f](https://github.com/layervai/qurl-integrations/commit/b94296f6a04d921c97a4b5c46e8665f66a402b07))
* **slack:** configure setup replay window ([#776](https://github.com/layervai/qurl-integrations/issues/776)) ([5346f50](https://github.com/layervai/qurl-integrations/commit/5346f50adbed96e761435f3b6d356b07afca7ba3))
* **slack:** continue thread_broadcast agent follow-ups ([#734](https://github.com/layervai/qurl-integrations/issues/734)) ([fddb824](https://github.com/layervai/qurl-integrations/commit/fddb824c2ac6fd74856d2c6a3973ac6970716f63)), closes [#714](https://github.com/layervai/qurl-integrations/issues/714)
* **slack:** deliver the agent's one-time link in-conversation, not via an invisible ephemeral ([#724](https://github.com/layervai/qurl-integrations/issues/724)) ([928bd06](https://github.com/layervai/qurl-integrations/commit/928bd06dfa2e8bd61ea91df9d87a6612ec57033e))
* **slack:** deliver the channel agent link via chat.postEphemeral so the card-replace can't overwrite it ([#727](https://github.com/layervai/qurl-integrations/issues/727)) ([033334b](https://github.com/layervai/qurl-integrations/commit/033334bf32e9ca3b807c28ba3a17c169d5882b25))
* **slack:** disclose generated agent replies ([#970](https://github.com/layervai/qurl-integrations/issues/970)) ([4d9b1f2](https://github.com/layervai/qurl-integrations/commit/4d9b1f26b4f752e5ae0617aac72d81339b35a95d))
* **slack:** disclose generated proposal narration ([#998](https://github.com/layervai/qurl-integrations/issues/998)) ([308bb47](https://github.com/layervai/qurl-integrations/commit/308bb47e58c2a48147922ae276645db04b4d1ba7))
* **slack:** drop channel uploads at the agent dispatch filter ([#1067](https://github.com/layervai/qurl-integrations/issues/1067)) ([f69998d](https://github.com/layervai/qurl-integrations/commit/f69998d37a3558bd54ccc59fba49afe691062252))
* **slack:** drop phantom views:write scope from install flow ([#549](https://github.com/layervai/qurl-integrations/issues/549)) ([77b3de8](https://github.com/layervai/qurl-integrations/commit/77b3de8516da7f07b839fce5051333b3d4187390))
* **slack:** drop the statecrawl prod check that can never fire ([#1108](https://github.com/layervai/qurl-integrations/issues/1108)) ([0e5d3b1](https://github.com/layervai/qurl-integrations/commit/0e5d3b1adac0aaccdd6170e84cad57bc0b771171))
* **slack:** emit qURL Connector install output ([#605](https://github.com/layervai/qurl-integrations/issues/605)) ([6ccc545](https://github.com/layervai/qurl-integrations/commit/6ccc54575ca3e0f9ffc5eec9fa1ba55efe07c7c9))
* **slack:** enforce agent scope boundaries ([#957](https://github.com/layervai/qurl-integrations/issues/957)) ([4af4dec](https://github.com/layervai/qurl-integrations/commit/4af4dece456e0c3c02cf349770529dcfc23e7ab6))
* **slack:** escape agent reply controls ([#785](https://github.com/layervai/qurl-integrations/issues/785)) ([fa52b65](https://github.com/layervai/qurl-integrations/commit/fa52b654f8c11e25fc5ac3b24aba8d8cd4e59151)), closes [#755](https://github.com/layervai/qurl-integrations/issues/755) [#794](https://github.com/layervai/qurl-integrations/issues/794)
* **slack:** escape display names in mrkdwn replies ([#748](https://github.com/layervai/qurl-integrations/issues/748)) ([99b8ca4](https://github.com/layervai/qurl-integrations/commit/99b8ca4a8b4c6c49eb951c8369921e83a6c2e56c))
* **slack:** fail closed when a mint does not confirm the kind-first contract ([#1041](https://github.com/layervai/qurl-integrations/issues/1041)) ([6cbf9ce](https://github.com/layervai/qurl-integrations/commit/6cbf9ced5a9d9b43b9d9d6ac6b06f6f2d5dfeb14))
* **slack:** handle unsupported agent media ([#971](https://github.com/layervai/qurl-integrations/issues/971)) ([da059e9](https://github.com/layervai/qurl-integrations/commit/da059e95fc58ab3f29c735a4be081a6685c38bea))
* **slack:** harden agent markdown replies ([#738](https://github.com/layervai/qurl-integrations/issues/738)) ([4861f2a](https://github.com/layervai/qurl-integrations/commit/4861f2a4ecf5d21af105e48aa6dc2b77c25c7b91))
* **slack:** harden connector install follow-ups ([#752](https://github.com/layervai/qurl-integrations/issues/752)) ([c564883](https://github.com/layervai/qurl-integrations/commit/c564883998c906518f439583d3b065582fbe9e14))
* **slack:** hide revoked tunnels from /qurl list; "No aliases found" for /qurl aliases ([#572](https://github.com/layervai/qurl-integrations/issues/572)) ([0be3573](https://github.com/layervai/qurl-integrations/commit/0be3573213563821b42c96678e7c6cfbf70b272f))
* **slack:** isolate Web API test transports ([#1087](https://github.com/layervai/qurl-integrations/issues/1087)) ([c01d198](https://github.com/layervai/qurl-integrations/commit/c01d1985f8b54ee54b3f6e4e2b74874e0207d580))
* **slack:** lameduck health before shutdown ([#783](https://github.com/layervai/qurl-integrations/issues/783)) ([b574fa9](https://github.com/layervai/qurl-integrations/commit/b574fa96a2aa3f5f77354bf77ff510b0b3ab5bca)), closes [#154](https://github.com/layervai/qurl-integrations/issues/154)
* **slack:** log the channel uploads the dispatch filter refuses ([#1090](https://github.com/layervai/qurl-integrations/issues/1090)) ([7795413](https://github.com/layervai/qurl-integrations/commit/77954133606f1422ed422e27500568267cfd2920))
* **slack:** make agent acks surface-exclusive ([#737](https://github.com/layervai/qurl-integrations/issues/737)) ([9d1140f](https://github.com/layervai/qurl-integrations/commit/9d1140f878189492f8e0442dbefaa16069d613b4))
* **slack:** make agent chat deterministic and zero-copy ([#969](https://github.com/layervai/qurl-integrations/issues/969)) ([4f68887](https://github.com/layervai/qurl-integrations/commit/4f688871b9eab34456604d214dfcdf23a3792792))
* **slack:** make slackEventFiles decode-only by construction ([#1055](https://github.com/layervai/qurl-integrations/issues/1055)) ([892dba7](https://github.com/layervai/qurl-integrations/commit/892dba702408bdbfd653668e0966ea3590207f49))
* **slack:** mint connector enrollment tokens ([#1010](https://github.com/layervai/qurl-integrations/issues/1010)) ([fa9abe1](https://github.com/layervai/qurl-integrations/commit/fa9abe15f1c95f2bf550c1ec0dd364d94563cfe2))
* **slack:** name resources in the agent list by their channel alias ([#730](https://github.com/layervai/qurl-integrations/issues/730)) ([6a8c08c](https://github.com/layervai/qurl-integrations/commit/6a8c08cb335845f12138ad6ea9afd9e7d85cd5d6))
* **slack:** owner sees /qurl list Edit button (+ unbreak duplicate-const build) ([#570](https://github.com/layervai/qurl-integrations/issues/570)) ([ecdc638](https://github.com/layervai/qurl-integrations/commit/ecdc638e55cdcfe859fc7f8dcd4f6d209f470c49))
* **slack:** page /qurl list until the channel allow-set is satisfied ([#590](https://github.com/layervai/qurl-integrations/issues/590)) ([#596](https://github.com/layervai/qurl-integrations/issues/596)) ([7c5e62b](https://github.com/layervai/qurl-integrations/commit/7c5e62bc7ea7cba1c43d1f40aa1d56f820439b60))
* **slack:** pin agent fail-open log contract ([#779](https://github.com/layervai/qurl-integrations/issues/779)) ([e145ad7](https://github.com/layervai/qurl-integrations/commit/e145ad7e78c0bb18aaac4b6fc80536f03aec1c3c))
* **slack:** pin passwordless and re-authenticate on every setup path ([#1117](https://github.com/layervai/qurl-integrations/issues/1117)) ([6d5e891](https://github.com/layervai/qurl-integrations/commit/6d5e8911f3740a07f9fbbfab145bee15afd14a26))
* **slack:** preserve Agent pane channel for access links ([#997](https://github.com/layervai/qurl-integrations/issues/997)) ([5597ef6](https://github.com/layervai/qurl-integrations/commit/5597ef694b4147511a559b8aefde95bd85b80403))
* **slack:** purge channel alias bindings when a resource is revoked ([#654](https://github.com/layervai/qurl-integrations/issues/654)) ([0c44eb3](https://github.com/layervai/qurl-integrations/commit/0c44eb3587d3b4650610e3434ac8b7b5179f32ce))
* **slack:** rate limit qurl oauth routes ([#841](https://github.com/layervai/qurl-integrations/issues/841)) ([f740275](https://github.com/layervai/qurl-integrations/commit/f74027532f8ff3d7d618c80f16000f56d4997e4f))
* **slack:** ration the agent turn budget so a slow turn still answers ([#994](https://github.com/layervai/qurl-integrations/issues/994)) ([248d39f](https://github.com/layervai/qurl-integrations/commit/248d39fd30a9dd7a15ff124a9c429f990b4ff8c1))
* **slack:** recognize Connector-disabled minting ([#939](https://github.com/layervai/qurl-integrations/issues/939)) ([d33dd1b](https://github.com/layervai/qurl-integrations/commit/d33dd1b780dcae00221f161d459e68199e7cd747))
* **slack:** redact view submission diagnostics ([#784](https://github.com/layervai/qurl-integrations/issues/784)) ([aa81e6e](https://github.com/layervai/qurl-integrations/commit/aa81e6e767f7f2acf68020036ef948816eb93058))
* **slack:** reject invalid agent inputs ([#968](https://github.com/layervai/qurl-integrations/issues/968)) ([19aadc7](https://github.com/layervai/qurl-integrations/commit/19aadc7db6abf0c55ff0c8cb9b54cb8ff3a518a0))
* **slack:** reload-merge-retry agent transcript on save conflict ([#666](https://github.com/layervai/qurl-integrations/issues/666)) ([#686](https://github.com/layervai/qurl-integrations/issues/686)) ([b988ef3](https://github.com/layervai/qurl-integrations/commit/b988ef3f8ea6c078b09e7a4786257eefb8f3c42e))
* **slack:** rename user resources copy ([#591](https://github.com/layervai/qurl-integrations/issues/591)) ([99db8f4](https://github.com/layervai/qurl-integrations/commit/99db8f4f28d2722e3292a144dbb2516bce5ebe8f))
* **slack:** render agent answers as markdown_text so channel replies format correctly ([#717](https://github.com/layervai/qurl-integrations/issues/717)) ([69970b6](https://github.com/layervai/qurl-integrations/commit/69970b6ea390e45ff83ae641945f68df53ededb4))
* **slack:** replace slash-command ack instead of unsupported delete_original ([#656](https://github.com/layervai/qurl-integrations/issues/656)) ([1bccd9f](https://github.com/layervai/qurl-integrations/commit/1bccd9f1b9cb7d00c11dd2e18745f6a6efc80700))
* **slack:** require explicit connector image fallback ([#746](https://github.com/layervai/qurl-integrations/issues/746)) ([c127309](https://github.com/layervai/qurl-integrations/commit/c12730943ec8db856fbcdfaeda16baa158f4fa43))
* **slack:** resolve /qurl aliases slugs via ListResources, not by-id ([#554](https://github.com/layervai/qurl-integrations/issues/554)) ([468e5f1](https://github.com/layervai/qurl-integrations/commit/468e5f17fa750347b9cb357dbcec46ea18b7b1e0))
* **slack:** resolve set/unset-display-name by channel alias, not just slug ([#669](https://github.com/layervai/qurl-integrations/issues/669)) ([f7a1eef](https://github.com/layervai/qurl-integrations/commit/f7a1eef542b00a08ed650c20256be1a225d25f97))
* **slack:** restore blockKitFieldElements const (unbreak main build — P0) ([#573](https://github.com/layervai/qurl-integrations/issues/573)) ([2c22377](https://github.com/layervai/qurl-integrations/commit/2c2237775096892be6556a1ea4a3e012b2439a76))
* **slack:** restore expose and feedback flows ([#606](https://github.com/layervai/qurl-integrations/issues/606)) ([993d72a](https://github.com/layervai/qurl-integrations/commit/993d72a93acb7e1a25639d422331bb57886d1e3b))
* **slack:** restore URL protect dropdown flow ([#647](https://github.com/layervai/qurl-integrations/issues/647)) ([f1bbc85](https://github.com/layervai/qurl-integrations/commit/f1bbc8586dc6d66ad91c232cd89380a0d2b57dfb))
* **slack:** restore URL resources in qurl list/get ([#599](https://github.com/layervai/qurl-integrations/issues/599)) ([c6e27ee](https://github.com/layervai/qurl-integrations/commit/c6e27ee0d9320e1ef8d797bcce9ab934552fab23))
* **slack:** route Slack events whose fields drift in type ([#1071](https://github.com/layervai/qurl-integrations/issues/1071)) ([cd74e79](https://github.com/layervai/qurl-integrations/commit/cd74e79e6345599288cf6a6b8f245d472a9b3c35))
* **slack:** sanitize API error responses ([#562](https://github.com/layervai/qurl-integrations/issues/562)) ([7891713](https://github.com/layervai/qurl-integrations/commit/78917133b4154bd8ec770ef81b561f549ad16ecf))
* **slack:** send connector bootstrap key_type ([#910](https://github.com/layervai/qurl-integrations/issues/910)) ([2e84809](https://github.com/layervai/qurl-integrations/commit/2e8480958f1517dbc9194fe069516c8c4b4f3af0))
* **slack:** show structured agent audit results ([#741](https://github.com/layervai/qurl-integrations/issues/741)) ([55a2ab1](https://github.com/layervai/qurl-integrations/commit/55a2ab1f8cbc85f6d95d699edc8b203c6e206b41)), closes [#704](https://github.com/layervai/qurl-integrations/issues/704)
* **slack:** show tunnel slug in /qurl aliases, never resource_id ([#552](https://github.com/layervai/qurl-integrations/issues/552)) ([85a2353](https://github.com/layervai/qurl-integrations/commit/85a2353b05c9463f4ba8a22984537bfb507ee763))
* **slack:** split follow-up gate from turn pool ([#739](https://github.com/layervai/qurl-integrations/issues/739)) ([a998c1c](https://github.com/layervai/qurl-integrations/commit/a998c1c2cf76fec4988b88d71d516c0e79baaed0)), closes [#719](https://github.com/layervai/qurl-integrations/issues/719)
* **slack:** split tunnel bootstrap key delivery ([#760](https://github.com/layervai/qurl-integrations/issues/760)) ([40ccfac](https://github.com/layervai/qurl-integrations/commit/40ccfacbac1748223a42c353592744ba72b8064d)), closes [#515](https://github.com/layervai/qurl-integrations/issues/515)
* **slack:** stop forcing Auth0 passwordless connection ([#577](https://github.com/layervai/qurl-integrations/issues/577)) ([3b7e408](https://github.com/layervai/qurl-integrations/commit/3b7e4088653f69b69e217773bd8a1c2e16e0e6a8))
* **slack:** stop promising canvases the media detection cannot see ([#1097](https://github.com/layervai/qurl-integrations/issues/1097)) ([8fc9f99](https://github.com/layervai/qurl-integrations/commit/8fc9f99d14a558a03ee09923ee3c8472edd9cbb6))
* **slack:** stop setup reruns from leaking API keys ([#608](https://github.com/layervai/qurl-integrations/issues/608)) ([a33c029](https://github.com/layervai/qurl-integrations/commit/a33c029bf50ffa8c1e0ac64c578deb91b199c7b9))
* **slack:** stop the agent from surfacing internal resource ids to users ([#728](https://github.com/layervai/qurl-integrations/issues/728)) ([9e78286](https://github.com/layervai/qurl-integrations/commit/9e7828682af2b3873c33b1dda3133b8165803988))
* **slack:** style OAuth browser pages ([#747](https://github.com/layervai/qurl-integrations/issues/747)) ([994995c](https://github.com/layervai/qurl-integrations/commit/994995cffaab50baabb595c7311040b4a053e161)), closes [#545](https://github.com/layervai/qurl-integrations/issues/545)
* **slack:** support enterprise guided tunnel tokens ([#535](https://github.com/layervai/qurl-integrations/issues/535)) ([fce958f](https://github.com/layervai/qurl-integrations/commit/fce958f7969c31fdbfcfe92ac7a55b4529645e51))
* **slack:** support public resource IDs ([#954](https://github.com/layervai/qurl-integrations/issues/954)) ([fc11fb5](https://github.com/layervai/qurl-integrations/commit/fc11fb58e1f0703dcaf923f4a6cc83d1049a2836))
* **slack:** surface binding-backed setup persist failures ([#735](https://github.com/layervai/qurl-integrations/issues/735)) ([487b7a5](https://github.com/layervai/qurl-integrations/commit/487b7a55092d37e3f821219c74e2213f310ff7b2))
* **slack:** tell a lost marker write from a lost race ([#1061](https://github.com/layervai/qurl-integrations/issues/1061)) ([f19642d](https://github.com/layervai/qurl-integrations/commit/f19642d0bc940cda845b3f3b060a5ec3d8727a5a))
* **slack:** throttle setup link minting ([#848](https://github.com/layervai/qurl-integrations/issues/848)) ([2a63763](https://github.com/layervai/qurl-integrations/commit/2a63763244a06371569ce13fc274cc0c8d0d3457))
* **slack:** unwrap Slack-linked URLs in typed protect-url ([#646](https://github.com/layervai/qurl-integrations/issues/646)) ([7973275](https://github.com/layervai/qurl-integrations/commit/797327546b9ada76a4d6bb490660ccc4bbf3b7fd))
* **slack:** upsert URL resources from agent ([#716](https://github.com/layervai/qurl-integrations/issues/716)) ([93485f5](https://github.com/layervai/qurl-integrations/commit/93485f51d8e234bd92decd65ce1342c2133b2301))
* **slack:** validate Auth0 audience endpoint drift ([#840](https://github.com/layervai/qurl-integrations/issues/840)) ([890d941](https://github.com/layervai/qurl-integrations/commit/890d941f8d9040d42294de0c3f53c3a18399d21e))
* **slack:** verify a.Run exact-prefix at runtime before delta graft ([#666](https://github.com/layervai/qurl-integrations/issues/666) follow-up) ([#687](https://github.com/layervai/qurl-integrations/issues/687)) ([a6344a8](https://github.com/layervai/qurl-integrations/commit/a6344a8d21e3d667c663fc5b312ec6a844f338bf))


### Performance Improvements

* **slack:** cache the agent's stable system+tools prefix ([#655](https://github.com/layervai/qurl-integrations/issues/655)) ([199d25f](https://github.com/layervai/qurl-integrations/commit/199d25f3b0ecff06d7b3a44ac58482c509b03122))
* **slack:** memoize agent channel resource scan per turn ([#660](https://github.com/layervai/qurl-integrations/issues/660)) ([#685](https://github.com/layervai/qurl-integrations/issues/685)) ([e2a630b](https://github.com/layervai/qurl-integrations/commit/e2a630bd1a895b991dd0e647b94ea469ad084f99))


### Reverts

* **slack:** drop /qurl list admin gate and channel-policy filter ([#459](https://github.com/layervai/qurl-integrations/issues/459)) ([01fba97](https://github.com/layervai/qurl-integrations/commit/01fba974a32627bb76ede6f5bd592f18a9b85fe7))

## Changelog
