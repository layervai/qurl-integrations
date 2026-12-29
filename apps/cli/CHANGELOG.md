# Changelog

## [4.18.0](https://github.com/layervai/qurl-integrations/compare/v4.17.0...v4.18.0) (2026-12-29)


### Features

* **cli:** Open a published sign-in domain with `qurl get admin.yourcompany.com`. The CLI asks the configured qURL API for the public resource ID. The same access and link verification checks apply. ([#2255](https://github.com/layervai/qurl-integrations/pull/2255))

## [4.17.0](https://github.com/layervai/qurl-integrations/compare/v4.16.0...v4.17.0) (2026-12-28)


### Features

* **cli:** Use `qurl publisher branding` to check the logo and colors. With an account key that has `qurl:branding` and `qurl:write`, use `qurl publisher logo`, `logo-background` and `page-background` to change them. ([#2253](https://github.com/layervai/qurl-integrations/pull/2253))

## [4.16.0](https://github.com/layervai/qurl-integrations/compare/v4.15.1...v4.16.0) (2026-12-28)


### Features

* **cli:** Manage custom domains, map a domain to a resource, and set the sign-in destination with `qurl domains`. ([#2252](https://github.com/layervai/qurl-integrations/pull/2252))
* **cli:** Use one link for multiple verified email domains and individual addresses. Pass a quoted list such as `--email-domain '*@example.org, *@example.net, guest@example.com'` to publish, create a rule, or update an existing resource with `qurl access configure`. ([#2248](https://github.com/layervai/qurl-integrations/pull/2248))

## [4.15.1](https://github.com/layervai/qurl-integrations/compare/v4.15.0...v4.15.1) (2026-12-28)


### Bug Fixes

* **cli:** Start and restart now allow time for the Connector to close a previous NHP session before the replacement starts serving. This also covers republishing a later serving epoch. The first epoch keeps the 30-second readiness limit. ([#2246](https://github.com/layervai/qurl-integrations/pull/2246))

## [4.15.0](https://github.com/layervai/qurl-integrations/compare/v4.14.0...v4.15.0) (2026-12-28)


### Features

* **cli:** The Linux Debian and RPM packages now include a socket service for automatic cross-zone paths on compatible systemd hosts. The service uses an isolated network namespace and leaves host IP forwarding and the host MPTCP path manager unchanged. Standalone binaries continue to work without the service. [Linux setup](https://github.com/layervai/qurl-integrations/blob/v4.15.0/apps/cli/README.md#multipath-tcp-on-managed-linux-hosts) ([#2244](https://github.com/layervai/qurl-integrations/pull/2244))

## [4.14.0](https://github.com/layervai/qurl-integrations/compare/v4.13.0...v4.14.0) (2026-12-26)


### Features

* **cli:** Linux now requests MPTCP automatically for direct multiplexed tunnels and falls back to TCP when necessary. A negotiated socket can still have one path. Set `QURL_MPTCP_INTERFACES=off` to disable automatic negotiation and extra knocks. Restart the daemon to apply new environment settings. [Linux setup](https://github.com/layervai/qurl-integrations/blob/v4.14.0/apps/cli/README.md#multipath-tcp-on-managed-linux-hosts) ([#2241](https://github.com/layervai/qurl-integrations/pull/2241))

## [4.13.0](https://github.com/layervai/qurl-integrations/compare/v4.12.0...v4.13.0) (2026-12-25)


### Features

* **cli:** authorize additional IPv4 paths for the embedded Connector on managed Linux MPTCP hosts. See the [setup instructions](https://github.com/layervai/qurl-integrations/blob/v4.13.0/apps/cli/README.md#multipath-tcp-on-managed-linux-hosts). ([#2237](https://github.com/layervai/qurl-integrations/pull/2237), [#2239](https://github.com/layervai/qurl-integrations/pull/2239))

## [4.12.0](https://github.com/layervai/qurl-integrations/compare/v4.11.3...v4.12.0) (2026-12-21)


### Features

* **cli:** verify issuer proofs before returning managed links ([#2218](https://github.com/layervai/qurl-integrations/issues/2218)) ([bd1d772](https://github.com/layervai/qurl-integrations/commit/bd1d7722bd47589d3366b4094cbdf7ef954db96f))

## [4.11.3](https://github.com/layervai/qurl-integrations/compare/v4.11.2...v4.11.3) (2026-12-19)


### Bug Fixes

* **cli:** require hybrid TLS for managed API and preview requests ([#2210](https://github.com/layervai/qurl-integrations/issues/2210)) ([d4b6884](https://github.com/layervai/qurl-integrations/commit/d4b6884884245cf3170c47f5bec70039e13c07a9))

## [4.11.2](https://github.com/layervai/qurl-integrations/compare/v4.11.1...v4.11.2) (2026-12-19)


### Bug Fixes

* **cli:** retry temporary session reservation refusals during controller drains ([#2208](https://github.com/layervai/qurl-integrations/issues/2208)) ([3d65e5e](https://github.com/layervai/qurl-integrations/commit/3d65e5e9d8888bbef0fb04201dd6e7e5633dc66f))

## [4.11.1](https://github.com/layervai/qurl-integrations/compare/v4.11.0...v4.11.1) (2026-12-18)


### Bug Fixes

* **cli:** re-admit shared tunnels promptly after forced controller loss ([#2206](https://github.com/layervai/qurl-integrations/issues/2206)) ([d55164c](https://github.com/layervai/qurl-integrations/commit/d55164c38f623f2f5d7227e2f8ffc2915a8aceda))

## [4.11.0](https://github.com/layervai/qurl-integrations/compare/v4.10.1...v4.11.0) (2026-12-18)


### Features

* **cli:** authenticate managed Connector tunnels with ML-DSA ([#2204](https://github.com/layervai/qurl-integrations/issues/2204)) ([b810d19](https://github.com/layervai/qurl-integrations/commit/b810d19b5da97ac82d765e9e6669bb8fb5e79c2c))

## [4.10.1](https://github.com/layervai/qurl-integrations/compare/v4.10.0...v4.10.1) (2026-12-17)


### Bug Fixes

* **cli:** allow interrupted GETs to survive connector readmission ([#2203](https://github.com/layervai/qurl-integrations/issues/2203)) ([1d7240e](https://github.com/layervai/qurl-integrations/commit/1d7240eff630897350a4c9f99e45670d8a373ffc))
* **cli:** recover a closed tunnel control stream during granted downloads ([#2201](https://github.com/layervai/qurl-integrations/issues/2201)) ([884f1b3](https://github.com/layervai/qurl-integrations/commit/884f1b39413417ee3de5ad80e33278dce10dc938))
* **cli:** recover granted downloads during tunnel rotation ([#2199](https://github.com/layervai/qurl-integrations/issues/2199)) ([9291ba6](https://github.com/layervai/qurl-integrations/commit/9291ba62be1044169c8f78a7aff6cbc26f4840bf))

## [4.10.0](https://github.com/layervai/qurl-integrations/compare/v4.9.4...v4.10.0) (2026-12-16)


### Features

* **cli:** verify local HTTPS origins and prefer hybrid ML-KEM ([#2195](https://github.com/layervai/qurl-integrations/issues/2195)) ([b652e10](https://github.com/layervai/qurl-integrations/commit/b652e109f5b95cc8d900752f7270c9ef39601682))

## [4.9.4](https://github.com/layervai/qurl-integrations/compare/v4.9.3...v4.9.4) (2026-12-15)


### Bug Fixes

* **cli:** verify short link routing with qurl-go v0.32.0 ([#2187](https://github.com/layervai/qurl-integrations/issues/2187)) ([0ce2ccb](https://github.com/layervai/qurl-integrations/commit/0ce2ccb877fc4d3684457118fdba17d4f202fbd4))

## [4.9.3](https://github.com/layervai/qurl-integrations/compare/v4.9.2...v4.9.3) (2026-12-15)


### Bug Fixes

* **cli:** use Connector v0.14.10 for ML-DSA certificate verification ([#2182](https://github.com/layervai/qurl-integrations/issues/2182)) ([a3d894b](https://github.com/layervai/qurl-integrations/commit/a3d894be05582ff1a13fe2ece9133ebd8677c94c))

## [4.9.2](https://github.com/layervai/qurl-integrations/compare/v4.9.1...v4.9.2) (2026-12-14)


### Dependencies

* **deps:** update AWS SDK and Go support modules ([#2178](https://github.com/layervai/qurl-integrations/pull/2178)) ([df48c3f](https://github.com/layervai/qurl-integrations/commit/df48c3f22e08e3e1a500bf941f0ace32141b7afc))

## [4.9.1](https://github.com/layervai/qurl-integrations/compare/v4.9.0...v4.9.1) (2026-12-12)


### Bug Fixes

* **cli:** report and verify hybrid Connector tunnel TLS ([#2149](https://github.com/layervai/qurl-integrations/issues/2149)) ([d9ed1d8](https://github.com/layervai/qurl-integrations/commit/d9ed1d87ea5b18caea4f6edd0eed96ac4740319d))
* **deps:** update Go and net security patches ([face396](https://github.com/layervai/qurl-integrations/commit/face39675076e79e7ddc316922366d68bd62795a))

## [4.9.0](https://github.com/layervai/qurl-integrations/compare/v4.8.0...v4.9.0) (2026-12-04)


### Features

* **cli:** support explicit device credential recovery ([#1516](https://github.com/layervai/qurl-integrations/issues/1516)) ([d0d7c49](https://github.com/layervai/qurl-integrations/commit/d0d7c49efc573411db4637817eb1486ed43b24a4))


### Bug Fixes

* **discord:** bind setup to a fresh durable owner identity ([#1676](https://github.com/layervai/qurl-integrations/issues/1676)) ([7db51ce](https://github.com/layervai/qurl-integrations/commit/7db51ce1d4a8201e1f5b0ee7732aa10af6d2417a))
* remove concrete non-production hostname defaults ([#1829](https://github.com/layervai/qurl-integrations/issues/1829)) ([c98952e](https://github.com/layervai/qurl-integrations/commit/c98952e31bfbd4f04fcb22e40bed7ae4e7161dbc))

## [4.8.0](https://github.com/layervai/qurl-integrations/compare/v4.7.1...v4.8.0) (2026-11-28)


### Features

* **cli:** let publishers require passkeys for email access ([#2117](https://github.com/layervai/qurl-integrations/issues/2117)) ([afce8c1](https://github.com/layervai/qurl-integrations/commit/afce8c10cc37715d9e51ad5f9506f85ef1e94c53))


### Bug Fixes

* **cli:** avoid identity preflights for supervised requests ([#2112](https://github.com/layervai/qurl-integrations/issues/2112)) ([b5ff82e](https://github.com/layervai/qurl-integrations/commit/b5ff82ebbe849aaadda6c4f8f410fbb410ead926))
* **cli:** show linked account email in whoami ([#2115](https://github.com/layervai/qurl-integrations/issues/2115)) ([cd4140c](https://github.com/layervai/qurl-integrations/commit/cd4140c2af4625d9d7017d23363b43f572cb8a11))

## [4.7.1](https://github.com/layervai/qurl-integrations/compare/v4.7.0...v4.7.1) (2026-11-26)


### Bug Fixes

* **cli:** confirm linked accounts and support headless setup ([#2113](https://github.com/layervai/qurl-integrations/issues/2113)) ([a1cd90f](https://github.com/layervai/qurl-integrations/commit/a1cd90f4cf1868e42373fceeb9c9440c1b4b5d2a))

## [4.7.0](https://github.com/layervai/qurl-integrations/compare/v4.6.0...v4.7.0) (2026-11-23)


### Features

* **cli:** accept protected Windows enrollment files ([#2064](https://github.com/layervai/qurl-integrations/issues/2064)) ([a8ba6f1](https://github.com/layervai/qurl-integrations/commit/a8ba6f1ad3f094586e550f36301c236d51789361))

## [4.6.0](https://github.com/layervai/qurl-integrations/compare/v4.5.0...v4.6.0) (2026-11-23)


### Features

* **cli:** report host product in agent registration version ([#2029](https://github.com/layervai/qurl-integrations/issues/2029)) ([f1f0a1b](https://github.com/layervai/qurl-integrations/commit/f1f0a1b364f903b88c1d0a034344be4c2593833f))


### Bug Fixes

* **ci:** match CLI production proof to visitor restart behavior ([#2085](https://github.com/layervai/qurl-integrations/issues/2085)) ([9d386fc](https://github.com/layervai/qurl-integrations/commit/9d386fcffbe14d8379bd0fbb99599fc4f2fcfe6e))
* **cli:** forget limits for confirmed resource tombstones ([#1954](https://github.com/layervai/qurl-integrations/issues/1954)) ([322a47e](https://github.com/layervai/qurl-integrations/commit/322a47e7cb424e41e488092861682f9bbbe46593))
* **cli:** report server lifetime for limited links ([#1953](https://github.com/layervai/qurl-integrations/issues/1953)) ([4fd8ae6](https://github.com/layervai/qurl-integrations/commit/4fd8ae639ea22843b02d3fef1afd821413c63c3c))

## [4.5.0](https://github.com/layervai/qurl-integrations/compare/v4.4.4...v4.5.0) (2026-11-23)


### Features

* **cli:** manage signed app identity per resource ([#2080](https://github.com/layervai/qurl-integrations/issues/2080)) ([b0c852a](https://github.com/layervai/qurl-integrations/commit/b0c852a541a0d5e8468961d147f0f0fac756ccc5))


### Bug Fixes

* **cli:** explain hourly invitation email limits ([#2016](https://github.com/layervai/qurl-integrations/issues/2016)) ([0cfdee1](https://github.com/layervai/qurl-integrations/commit/0cfdee16280174ad8b454e0ab8045104e2b0edd4))

## [4.4.4](https://github.com/layervai/qurl-integrations/compare/v4.4.3...v4.4.4) (2026-11-18)


### Bug Fixes

* **cli:** return confirmed identity when local publish setup fails ([#2070](https://github.com/layervai/qurl-integrations/issues/2070)) ([bce911c](https://github.com/layervai/qurl-integrations/commit/bce911c97492e7da1b167f42f5beb4522d2f568b))

## [4.4.3](https://github.com/layervai/qurl-integrations/compare/v4.4.2...v4.4.3) (2026-11-16)


### Bug Fixes

* **cli:** document Go dependency verification for release builds ([#2060](https://github.com/layervai/qurl-integrations/issues/2060)) ([acbe159](https://github.com/layervai/qurl-integrations/commit/acbe15942be409337a674d1064e961f170c31e01))

## [4.4.2](https://github.com/layervai/qurl-integrations/compare/v4.4.1...v4.4.2) (2026-11-16)


### Bug Fixes

* **cli:** release direct UDP compatibility ([#2047](https://github.com/layervai/qurl-integrations/issues/2047)) ([080d407](https://github.com/layervai/qurl-integrations/commit/080d407c3349f6f89aa43939f5f4c63699f8ec85))

## [4.4.1](https://github.com/layervai/qurl-integrations/compare/v4.4.0...v4.4.1) (2026-11-15)


### Bug Fixes

* **cli:** use Connector v0.14.6 ([#2042](https://github.com/layervai/qurl-integrations/issues/2042)) ([115b6a0](https://github.com/layervai/qurl-integrations/commit/115b6a013d662eaf90e112ffe4e61d64f10e46fc))

## [4.4.0](https://github.com/layervai/qurl-integrations/compare/v4.3.1...v4.4.0) (2026-11-15)


### Features

* **cli:** set CRID credit prices ([#2040](https://github.com/layervai/qurl-integrations/issues/2040)) ([afb7422](https://github.com/layervai/qurl-integrations/commit/afb7422e3f287f660e1aa477b34a13c11de989fb))

## [4.3.1](https://github.com/layervai/qurl-integrations/compare/v4.3.0...v4.3.1) (2026-11-15)


### Bug Fixes

* **cli:** accept the stopped Connector conflict in release checks ([#2036](https://github.com/layervai/qurl-integrations/issues/2036)) ([deb373f](https://github.com/layervai/qurl-integrations/commit/deb373f00c4c6ea40710d7f8ca28e2513e70ad88))

## [4.3.0](https://github.com/layervai/qurl-integrations/compare/v4.2.0...v4.3.0) (2026-11-15)


### Features

* **cli:** support scheduled invitations ([#2033](https://github.com/layervai/qurl-integrations/issues/2033)) ([b2313bc](https://github.com/layervai/qurl-integrations/commit/b2313bc05c0abb57a35d4b77ddd3ae55a9e3a670))

## [4.2.0](https://github.com/layervai/qurl-integrations/compare/v4.1.0...v4.2.0) (2026-11-13)


### Features

* **cli:** add local and account-synced access rules ([#1656](https://github.com/layervai/qurl-integrations/issues/1656)) ([1f8afdb](https://github.com/layervai/qurl-integrations/commit/1f8afdbe105863a51d866be8b02846b1668082bd))
* **cli:** name Sandbox URL apps from their homepage ([#2020](https://github.com/layervai/qurl-integrations/issues/2020)) ([06c0cf3](https://github.com/layervai/qurl-integrations/commit/06c0cf350e4e7f87ca98e56c4356e909c0d5a694))
* **cli:** show Stripe account status and add qurl payments disconnect ([#1995](https://github.com/layervai/qurl-integrations/issues/1995)) ([54fc086](https://github.com/layervai/qurl-integrations/commit/54fc08661943b9db62df0b4e378c27a2eeca9843))


### Bug Fixes

* **cli:** hide revoked resources from the default list ([#2017](https://github.com/layervai/qurl-integrations/issues/2017)) ([aa85e77](https://github.com/layervai/qurl-integrations/commit/aa85e7799c24475f2e9b5f92eb5d323ef6786981))
* **cli:** recover unsaved public link limits on republish ([#1951](https://github.com/layervai/qurl-integrations/issues/1951)) ([211d96a](https://github.com/layervai/qurl-integrations/commit/211d96ac3c7299f3697516925e9f4eef72ae174c))
* **cli:** report partial publication and confirm link settings ([#1952](https://github.com/layervai/qurl-integrations/issues/1952)) ([1d25ad3](https://github.com/layervai/qurl-integrations/commit/1d25ad3b421ff634101b85cab89db7300e668793))

## [4.1.0](https://github.com/layervai/qurl-integrations/compare/v4.0.1...v4.1.0) (2026-11-10)


### Features

* **cli:** set a price and connect Stripe from the publisher device ([#1999](https://github.com/layervai/qurl-integrations/issues/1999)) ([0213c22](https://github.com/layervai/qurl-integrations/commit/0213c225316cf856ef666c2f87856c35a708f5c8))
* **cli:** set a secret origin header on a remote URL resource ([#2012](https://github.com/layervai/qurl-integrations/issues/2012)) ([204c9eb](https://github.com/layervai/qurl-integrations/commit/204c9eb355fdbc1edc40e62bf7edb34e60787678))

## [4.0.1](https://github.com/layervai/qurl-integrations/compare/v4.0.0...v4.0.1) (2026-11-10)


### Bug Fixes

* **ci:** keep the CLI Linux lifecycle gate on Ubuntu 24.04 ([#2003](https://github.com/layervai/qurl-integrations/issues/2003)) ([656111e](https://github.com/layervai/qurl-integrations/commit/656111ee35a48223afba5faf0cc7d605ae438c2f))
* **cli:** require the granted origin for a peer refusal ([#2009](https://github.com/layervai/qurl-integrations/issues/2009)) ([a206c42](https://github.com/layervai/qurl-integrations/commit/a206c42e3f82599ab24ffd104997e098b03c2695))

## [4.0.0](https://github.com/layervai/qurl-integrations/compare/v3.7.1...v4.0.0) (2026-11-07)


### ⚠ BREAKING CHANGES

* **cli:** require a public name when publishing ([#1992](https://github.com/layervai/qurl-integrations/issues/1992))

### Features

* **cli:** require a public name when publishing ([#1992](https://github.com/layervai/qurl-integrations/issues/1992)) ([ba6d4a7](https://github.com/layervai/qurl-integrations/commit/ba6d4a72449fd77a60d35c264a25baa4f385e70f))


### Bug Fixes

* **cli:** preserve publisher streams through session renewal ([#1984](https://github.com/layervai/qurl-integrations/issues/1984)) ([a0e0ba4](https://github.com/layervai/qurl-integrations/commit/a0e0ba4d07d7b03f4ab47243d146ae22d63d074d))

## [3.7.1](https://github.com/layervai/qurl-integrations/compare/v3.7.0...v3.7.1) (2026-11-03)


### Bug Fixes

* **cli:** retain real user service paths in daemon journeys ([#1976](https://github.com/layervai/qurl-integrations/issues/1976)) ([f5079ce](https://github.com/layervai/qurl-integrations/commit/f5079ce6eadfb4cf97c95f82acc4f6069b862ddc))

## [3.7.0](https://github.com/layervai/qurl-integrations/compare/v3.6.1...v3.7.0) (2026-11-03)


### Features

* add CRID Stripe payment commands and policy flags ([#1879](https://github.com/layervai/qurl-integrations/issues/1879)) ([3883553](https://github.com/layervai/qurl-integrations/commit/3883553341faa3af51b8f4a13c7980fc0008e08f))
* **cli:** configure exact email-domain access policies ([#1970](https://github.com/layervai/qurl-integrations/issues/1970)) ([5310365](https://github.com/layervai/qurl-integrations/commit/531036524a1625753b3b6facb1352992abe4b693))
* **cli:** let host apps name themselves in the User-Agent ([#1657](https://github.com/layervai/qurl-integrations/issues/1657)) ([80ca51a](https://github.com/layervai/qurl-integrations/commit/80ca51a1e5c69d84f6765a6b21c48e0cb637b955))
* **cli:** show the first-use Terms notice without prompting ([#1730](https://github.com/layervai/qurl-integrations/issues/1730)) ([e05286a](https://github.com/layervai/qurl-integrations/commit/e05286aa7f5252f11b01688f19a84e6f74e2647d))


### Bug Fixes

* **cli:** bind daemon control to its state namespace ([#1747](https://github.com/layervai/qurl-integrations/issues/1747)) ([87a9dfe](https://github.com/layervai/qurl-integrations/commit/87a9dfecf60a0cd6fec90589ab2d935f86a633e7))
* **cli:** confirm committed revocation after stopping local sharing ([#1708](https://github.com/layervai/qurl-integrations/issues/1708)) ([081f004](https://github.com/layervai/qurl-integrations/commit/081f004dcf7ff774ce3467f8057e1270e176c2c7))
* **cli:** keep daemon diagnostic timestamps unambiguous ([#1852](https://github.com/layervai/qurl-integrations/issues/1852)) ([6989c7d](https://github.com/layervai/qurl-integrations/commit/6989c7ddfa86f929dd54b35b44d5e18d61641d99))
* **cli:** preserve host product in native daemon jobs ([#1728](https://github.com/layervai/qurl-integrations/issues/1728)) ([7053bb9](https://github.com/layervai/qurl-integrations/commit/7053bb91277502226aa0ee1df2a85f6b867f3b7e)), closes [#1658](https://github.com/layervai/qurl-integrations/issues/1658)


### Performance Improvements

* **cli:** cross-compile images with a native compiler ([#1699](https://github.com/layervai/qurl-integrations/issues/1699)) ([4d172bc](https://github.com/layervai/qurl-integrations/commit/4d172bc69e376e0da27cbe5bd2f8a62bb900fd5d))

## [3.6.1](https://github.com/layervai/qurl-integrations/compare/v3.6.0...v3.6.1) (2026-10-24)


### Bug Fixes

* **cli:** offer email code, Google and password for account setup ([#1643](https://github.com/layervai/qurl-integrations/issues/1643)) ([ddd5d56](https://github.com/layervai/qurl-integrations/commit/ddd5d56f00cc473c8ae885d9970d4add89c5f7a7))

## [3.6.0](https://github.com/layervai/qurl-integrations/compare/v3.5.0...v3.6.0) (2026-10-22)


### Features

* **cli:** add commands for per-CRID preview metadata ([#1587](https://github.com/layervai/qurl-integrations/issues/1587)) ([0c07054](https://github.com/layervai/qurl-integrations/commit/0c07054af9653f5f992490c72941f1c05534bf04))
* **cli:** publish and manage private consumer access ([#1586](https://github.com/layervai/qurl-integrations/issues/1586)) ([d7373c3](https://github.com/layervai/qurl-integrations/commit/d7373c3ffcba91d610bf64f2a435dcec50cf2020))
* **cli:** say when a saved copy of the qURL agent skill is too old ([#1582](https://github.com/layervai/qurl-integrations/issues/1582)) ([3e79d0e](https://github.com/layervai/qurl-integrations/commit/3e79d0edece0b215dc403ff04ca52aae5edcc874))
* **cli:** set a public name for each CRID ([#1598](https://github.com/layervai/qurl-integrations/issues/1598)) ([ffeb4a3](https://github.com/layervai/qurl-integrations/commit/ffeb4a380fa433370cec2e3284dafd27d92b6e65))
* **cli:** support private Windows file origins ([#1532](https://github.com/layervai/qurl-integrations/issues/1532)) ([eb5c529](https://github.com/layervai/qurl-integrations/commit/eb5c529d26cb1b768bc6d21698ac3cca7af4680a))


### Bug Fixes

* **ci:** pin anonymous CRID journey settings ([#1614](https://github.com/layervai/qurl-integrations/issues/1614)) ([2280e94](https://github.com/layervai/qurl-integrations/commit/2280e94073769a19e2de7533a6c0b4542deaaa57))
* **ci:** prove exact CLI candidates against production before release ([#1607](https://github.com/layervai/qurl-integrations/issues/1607)) ([edd3e76](https://github.com/layervai/qurl-integrations/commit/edd3e760e3ce13b520539dfc1c9dc4c77b6b8feb))
* **cli:** clean up local routes after confirmed committed revocation ([#1517](https://github.com/layervai/qurl-integrations/issues/1517)) ([c53ae04](https://github.com/layervai/qurl-integrations/commit/c53ae04dd520a274b5e7c5f2f52a1353599846ba))
* **cli:** explain service-reported publisher verification ([#1608](https://github.com/layervai/qurl-integrations/issues/1608)) ([4cce8b7](https://github.com/layervai/qurl-integrations/commit/4cce8b704e716f4a336429d068a21cc134d250e6))
* **cli:** explain verified publisher status in help ([#1593](https://github.com/layervai/qurl-integrations/issues/1593)) ([6d1c367](https://github.com/layervai/qurl-integrations/commit/6d1c367effb82bc6506c36c567b4f990acec139f))
* **cli:** get reads the device key only when the link request sends it ([#1583](https://github.com/layervai/qurl-integrations/issues/1583)) ([af0b4db](https://github.com/layervai/qurl-integrations/commit/af0b4db14cdd91ec85237b84cb457cf4fe87c85f))
* **cli:** keep the share daemon running after a package upgrade ([#1591](https://github.com/layervai/qurl-integrations/issues/1591)) ([31e5159](https://github.com/layervai/qurl-integrations/commit/31e5159d36635b11e33aff37ade089193a1fef21))
* **cli:** log a Windows daemon job that cannot be parsed ([#1592](https://github.com/layervai/qurl-integrations/issues/1592)) ([57e8f53](https://github.com/layervai/qurl-integrations/commit/57e8f53b12f1ff6c0ad6fd31b0359d438b29018c))
* **cli:** qurl access exits with the code its failure means ([#1603](https://github.com/layervai/qurl-integrations/issues/1603)) ([7ab4382](https://github.com/layervai/qurl-integrations/commit/7ab43825ee4714ce563f2fb6a077d2fce94bf1fe))
* **cli:** use the released production CRID configuration ([#1615](https://github.com/layervai/qurl-integrations/issues/1615)) ([cf627d9](https://github.com/layervai/qurl-integrations/commit/cf627d906916cd78e025ea333dbcc29447bfaaf4))
* patch Go security and align sandbox fixtures ([#1611](https://github.com/layervai/qurl-integrations/issues/1611)) ([05ea8df](https://github.com/layervai/qurl-integrations/commit/05ea8df07d58362bdecf5260ca5981f4936e4622))

## [3.5.0](https://github.com/layervai/qurl-integrations/compare/v3.4.1...v3.5.0) (2026-10-09)


### Features

* **cli:** get asks for a CRID link first where the deployment offers it, also on a machine that has only an account key (no change with the deployment this release ships) ([4e5266d](https://github.com/layervai/qurl-integrations/commit/4e5266d00d43e04cad1fb890de970f5badc83ca3))

## [3.4.1](https://github.com/layervai/qurl-integrations/compare/v3.4.0...v3.4.1) (2026-10-09)


### Bug Fixes

* **cli:** say what a code shows, and from whom to take one ([#1576](https://github.com/layervai/qurl-integrations/issues/1576)) ([105c7aa](https://github.com/layervai/qurl-integrations/commit/105c7aabc4ed84a0ecdf8027585b2afc1f01f556))

## [3.4.0](https://github.com/layervai/qurl-integrations/compare/v3.3.1...v3.4.0) (2026-10-09)


### Features

* **cli:** add and remove device grants without replacing the list ([0844a34](https://github.com/layervai/qurl-integrations/commit/0844a34030160e467912d66781998ac6b281eda3))
* **cli:** let people without the CLI ask for access to a private resource ([fcc9905](https://github.com/layervai/qurl-integrations/commit/fcc9905251753d94c8a6232b629fa4e590cb01ae))
* **cli:** publish is private unless --public ([0844a34](https://github.com/layervai/qurl-integrations/commit/0844a34030160e467912d66781998ac6b281eda3))


### Bug Fixes

* **cli:** say "not said" when the service does not list who has access ([5a591fe](https://github.com/layervai/qurl-integrations/commit/5a591fe2ec115614874ea77f3aeda0ad3eaed1e6))
* **deps:** build the CLI and Slack images with Go 1.26.9 ([#1574](https://github.com/layervai/qurl-integrations/issues/1574)) ([56ca8ef](https://github.com/layervai/qurl-integrations/commit/56ca8efa35c15e0e229592525d73256afb13786f))

## [3.3.1](https://github.com/layervai/qurl-integrations/compare/v3.3.0...v3.3.1) (2026-10-06)


### Bug Fixes

* **cli:** the journey reads the publisher and creation date that inspect writes ([#1560](https://github.com/layervai/qurl-integrations/issues/1560)) ([8dd72dd](https://github.com/layervai/qurl-integrations/commit/8dd72dd56145fb9053f522a523cc12658c3cf2a5))

## [3.3.0](https://github.com/layervai/qurl-integrations/compare/v3.2.0...v3.3.0) (2026-10-06)


### Features

* **cli:** get opens a public resource with only its CRID ([#1557](https://github.com/layervai/qurl-integrations/issues/1557)) ([902fa8d](https://github.com/layervai/qurl-integrations/commit/902fa8dd27a70ba2c4a44d20423a8cbd73e3e90d))
* **cli:** seal new local device state to the TPM when one is available; LAYERV_KEY_PROVIDER=file opts out ([63d912b](https://github.com/layervai/qurl-integrations/commit/63d912ba99680d5f813237d430e1474e38a2ec91))
* **cli:** show a CRID's publisher and creation date ([#1550](https://github.com/layervai/qurl-integrations/issues/1550)) ([b5f959f](https://github.com/layervai/qurl-integrations/commit/b5f959fc0b9934125c7e923baf83c645a6e34462))
* **cli:** support private device grants ([127fb9e](https://github.com/layervai/qurl-integrations/commit/127fb9e690a78e6b832a2211e3e5cbb1a2b2c01a))
* **cli:** whoami shows which key storage protects local state ([63d912b](https://github.com/layervai/qurl-integrations/commit/63d912ba99680d5f813237d430e1474e38a2ec91))


### Bug Fixes

* **cli:** a TPM that is not responding exits 11 (unavailable) instead of 3 ([63d912b](https://github.com/layervai/qurl-integrations/commit/63d912ba99680d5f813237d430e1474e38a2ec91))
* **cli:** correct the public-CRID text, and keep a refresh on the request that worked ([#1559](https://github.com/layervai/qurl-integrations/issues/1559)) ([6403197](https://github.com/layervai/qurl-integrations/commit/64031970e84ba26067edaca0853ddefe4b5b8300))
* **cli:** explain a share or get "not found" result and how a private resource is opened ([e419a20](https://github.com/layervai/qurl-integrations/commit/e419a201e93ce37002ec5209fa6373c8922824a8))
* **cli:** omit unset creation dates and reword publisher refusals ([#1551](https://github.com/layervai/qurl-integrations/issues/1551)) ([bb2ccef](https://github.com/layervai/qurl-integrations/commit/bb2ccef514d2453907ae8b3cac7145e4308df80f))

## [3.2.0](https://github.com/layervai/qurl-integrations/compare/v3.1.0...v3.2.0) (2026-09-30)


### Features

* **cli:** whoami shows the device public key ([03fd58c](https://github.com/layervai/qurl-integrations/commit/03fd58cf4ee0e4cd9e1317af7d593ad142ff5b0c))


### Bug Fixes

* **cli:** whoami no longer prints the API key prefix. For -o json consumers: api_key.key_prefix is removed; use api_key.key_id ([03fd58c](https://github.com/layervai/qurl-integrations/commit/03fd58cf4ee0e4cd9e1317af7d593ad142ff5b0c))

## [3.1.0](https://github.com/layervai/qurl-integrations/compare/v3.0.0...v3.1.0) (2026-09-29)


### Features

* **cli:** support sealed anonymous enrollment and supervised requests ([#1515](https://github.com/layervai/qurl-integrations/issues/1515)) ([ceb0018](https://github.com/layervai/qurl-integrations/commit/ceb00182fd9e227d07bcc0fb32cad27b9e27b5ad))


### Bug Fixes

* **cli:** install without sudo or Homebrew on fresh machines ([#1540](https://github.com/layervai/qurl-integrations/issues/1540)) ([cb4e0fd](https://github.com/layervai/qurl-integrations/commit/cb4e0fd4b55baa16a848bbe3edc3648694413dbf))
* **cli:** make Linux sandbox and loose-directory errors actionable ([#1541](https://github.com/layervai/qurl-integrations/issues/1541)) ([6b2a74c](https://github.com/layervai/qurl-integrations/commit/6b2a74c6433e7f391b0a9976947acbaa2aaf6031))

## [3.0.0](https://github.com/layervai/qurl-integrations/compare/v2.6.0...v3.0.0) (2026-09-28)


### ⚠ BREAKING CHANGES

* **cli:** All commands that open device state, including list, whoami, and get, require --supervision external or QURL_DAEMON_SUPERVISION=external when the state belongs to an external supervisor. Set the mode before upgrading these installations.

### Features

* **cli:** preserve private file origins through offline conversion ([#1514](https://github.com/layervai/qurl-integrations/issues/1514)) ([096a0df](https://github.com/layervai/qurl-integrations/commit/096a0df6fea1575e298d2bacf1ca736d8d85c5f0))
* **cli:** publish without signup and add optional account recovery ([#1510](https://github.com/layervai/qurl-integrations/issues/1510)) ([1de5926](https://github.com/layervai/qurl-integrations/commit/1de5926e4fda81ac45c9f7d7f44c3ec9191f90ee))


### Bug Fixes

* **cli:** bound remote journey sessions for sandbox drains ([#1524](https://github.com/layervai/qurl-integrations/issues/1524)) ([3ba98c6](https://github.com/layervai/qurl-integrations/commit/3ba98c6a507a621209cab308629b1a104f1b3ada))
* **cli:** verify tunnel TLS certificates by default ([#1508](https://github.com/layervai/qurl-integrations/issues/1508)) ([59401f0](https://github.com/layervai/qurl-integrations/commit/59401f0bb3a0a3def3b2674fb5a3fccde660f9d0))

## [2.6.0](https://github.com/layervai/qurl-integrations/compare/v2.5.4...v2.6.0) (2026-09-17)


### Features

* **cli:** accept a runtime request-header overlay on the share daemon socket ([#1429](https://github.com/layervai/qurl-integrations/issues/1429)) ([a1146b6](https://github.com/layervai/qurl-integrations/commit/a1146b66b03549d1dac73c79022083f50ae164bf))
* **cli:** add external supervision mode for the share daemon ([#1426](https://github.com/layervai/qurl-integrations/issues/1426)) ([8a3c48f](https://github.com/layervai/qurl-integrations/commit/8a3c48f2a615d246d6819cef83115cf699d97bd4))
* **cli:** enroll a device from a one-shot token file under external supervision ([#1428](https://github.com/layervai/qurl-integrations/issues/1428)) ([9a98181](https://github.com/layervai/qurl-integrations/commit/9a98181293e2f896ec6aeac0b493365e51503461))
* **cli:** let restart move a local share to a new loopback target ([#1424](https://github.com/layervai/qurl-integrations/issues/1424)) ([5e6057c](https://github.com/layervai/qurl-integrations/commit/5e6057c1290ccda7ed9b732567ac9381827a9627))
* **cli:** open sealed agent state when LAYERV_KEY_PROVIDER selects a key provider ([#1425](https://github.com/layervai/qurl-integrations/issues/1425)) ([a291950](https://github.com/layervai/qurl-integrations/commit/a29195022677214a7f13cdfea5e1a5e116e789b4))


### Bug Fixes

* **cli:** resolve the share daemon socket under a configurable runtime dir ([#1427](https://github.com/layervai/qurl-integrations/issues/1427)) ([2badde7](https://github.com/layervai/qurl-integrations/commit/2badde7f013f139fd1d0a85f8fcefa09835245b7))
* **cli:** use released production trust and hosts in capacity harness ([#1469](https://github.com/layervai/qurl-integrations/issues/1469)) ([bd44f9e](https://github.com/layervai/qurl-integrations/commit/bd44f9ef7f79765d05bb935a666941c35a78091c))

## [2.5.4](https://github.com/layervai/qurl-integrations/compare/v2.5.3...v2.5.4) (2026-09-15)


### Bug Fixes

* **cli:** include production share verification settings ([#1463](https://github.com/layervai/qurl-integrations/issues/1463)) ([d6626c1](https://github.com/layervai/qurl-integrations/commit/d6626c164c4e30a8e2b447b2018cf271de89d1ca))

## [2.5.3](https://github.com/layervai/qurl-integrations/compare/v2.5.2...v2.5.3) (2026-09-15)


### Bug Fixes

* **cli:** wait for macOS daemon shutdown during upgrades ([#1461](https://github.com/layervai/qurl-integrations/issues/1461)) ([a7c9728](https://github.com/layervai/qurl-integrations/commit/a7c97281108d223ca7f5b7ee13bbbbdfe88d3158))

## [2.5.2](https://github.com/layervai/qurl-integrations/compare/v2.5.1...v2.5.2) (2026-09-15)


### Bug Fixes

* **cli:** replace deprecated Homebrew postflight hook ([#1459](https://github.com/layervai/qurl-integrations/issues/1459)) ([1f45ff4](https://github.com/layervai/qurl-integrations/commit/1f45ff43d570d6bbeaf64ebed688217883c4c000))

## [2.5.1](https://github.com/layervai/qurl-integrations/compare/v2.5.0...v2.5.1) (2026-09-15)


### Bug Fixes

* **cli:** require production Hub trust in public releases ([#1457](https://github.com/layervai/qurl-integrations/issues/1457)) ([44e3f48](https://github.com/layervai/qurl-integrations/commit/44e3f4822cd9e19124bf3960cb04796bfcc49dcf))

## [2.5.0](https://github.com/layervai/qurl-integrations/compare/v2.4.0...v2.5.0) (2026-09-11)


### ⚠ BREAKING CHANGES

* **cli:** Share and browser commands require deployment verification settings. Unsigned direct or pre-signed responses are rejected. Issuer-only settings support local verification; downloads also require transport settings.

### Bug Fixes

* **ci:** replace CLI M2M tokens with scoped automation keys ([#1431](https://github.com/layervai/qurl-integrations/issues/1431)) ([4dc4d93](https://github.com/layervai/qurl-integrations/commit/4dc4d933c6a837ab0211184cfb787452f4e61b11))
* **cli:** bind shared links to the advertised CRID ([#1418](https://github.com/layervai/qurl-integrations/issues/1418)) ([fae32e5](https://github.com/layervai/qurl-integrations/commit/fae32e5856fe77992550dba07272f126fd96801f))
* **cli:** explain account-wide Connector quota limits ([#1435](https://github.com/layervai/qurl-integrations/issues/1435)) ([33a49cc](https://github.com/layervai/qurl-integrations/commit/33a49ccd225ae1ea582f7922f851a63b8feec0e3))
* **cli:** resume interrupted device enrollment ([#1447](https://github.com/layervai/qurl-integrations/issues/1447)) ([75a670c](https://github.com/layervai/qurl-integrations/commit/75a670c9569110421229cfba15612b9eb0762813))

## [2.4.0](https://github.com/layervai/qurl-integrations/compare/v2.3.3...v2.4.0) (2026-09-08)


### ⚠ BREAKING CHANGES

* **cli:** Resource commands and native Connector continuity require CRID. Resource public keys are verification data. Old protocol fields and resource journals are rejected without conversion. Before starting fresh, preserve unresolved state, stop the daemon, revoke its device key, move the complete state directory aside, then log in and publish again with new CRIDs.

### Features

* **cli:** use CRID for Connector continuity and resource management ([8779071](https://github.com/layervai/qurl-integrations/commit/877907180c1220ec6ea325c95704818bab926a75))

## [2.3.3](https://github.com/layervai/qurl-integrations/compare/v2.3.2...v2.3.3) (2026-09-07)


### Bug Fixes

* **cli:** model crash in warm-restart soak ([#1402](https://github.com/layervai/qurl-integrations/issues/1402)) ([238dacf](https://github.com/layervai/qurl-integrations/commit/238dacf5e1f60d6a0a6a8fe2c6d04664cf6e0ed7))
* **cli:** recover tunnel sessions after control loss ([#1414](https://github.com/layervai/qurl-integrations/issues/1414)) ([ac94aa3](https://github.com/layervai/qurl-integrations/commit/ac94aa380c7f8b5553b4e3d9ccfece7886de2e32))

## [2.3.2](https://github.com/layervai/qurl-integrations/compare/v2.3.1...v2.3.2) (2026-09-05)


### Bug Fixes

* **ci:** keep macOS grant probe on direct egress ([#1307](https://github.com/layervai/qurl-integrations/issues/1307)) ([e730dbf](https://github.com/layervai/qurl-integrations/commit/e730dbf6c66f2168d813999709a7c4a6a4db8dbd))

## [2.3.1](https://github.com/layervai/qurl-integrations/compare/v2.3.0...v2.3.1) (2026-09-05)


### Bug Fixes

* **cli:** recover reauthorized headless sharing state ([#1388](https://github.com/layervai/qurl-integrations/issues/1388)) ([100e8ad](https://github.com/layervai/qurl-integrations/commit/100e8adee4b4d3966adc142f878b0b05f0a592ea))

## [2.3.0](https://github.com/layervai/qurl-integrations/compare/v2.2.0...v2.3.0) (2026-09-05)


### Features

* **cli:** add a per-share session group mode for the local daemon ([#1331](https://github.com/layervai/qurl-integrations/issues/1331)) ([ed2c047](https://github.com/layervai/qurl-integrations/commit/ed2c0475612f91bf4949e756af815bbf8698db8b))
* **cli:** serve every local share on one Connector session ([#1326](https://github.com/layervai/qurl-integrations/issues/1326)) ([946d0f5](https://github.com/layervai/qurl-integrations/commit/946d0f59db6bfe6e0ac51bbe0b0b8724bce84a2e))


### Bug Fixes

* **cli:** allow Connector name reuse after deletion ([#1384](https://github.com/layervai/qurl-integrations/issues/1384)) ([e7b8345](https://github.com/layervai/qurl-integrations/commit/e7b83451ee65678d734724c9e7773423a8e860a9))
* **cli:** bound retired and pending Connector resource memories ([#1334](https://github.com/layervai/qurl-integrations/issues/1334)) ([a92fbe3](https://github.com/layervai/qurl-integrations/commit/a92fbe3418648711ba52e91fa9aa31a704fd646b))
* **cli:** converge a deleted share's row when its Connector ID was rebound ([#1341](https://github.com/layervai/qurl-integrations/issues/1341)) ([5dbd819](https://github.com/layervai/qurl-integrations/commit/5dbd81920a9860580f1cbc4898847b71956318ee))
* **cli:** cut saturated live-tailed chains at the link before the share ([#1336](https://github.com/layervai/qurl-integrations/issues/1336)) ([549bff4](https://github.com/layervai/qurl-integrations/commit/549bff4fd50f861699ad6c676031952ebefbfbdf))
* **cli:** keep a platform-refused route retrying instead of turning it off ([#1330](https://github.com/layervai/qurl-integrations/issues/1330)) ([cc2d6df](https://github.com/layervai/qurl-integrations/commit/cc2d6df25700a21ae745d5a544cd30457298c694))
* **cli:** keep live default-ID chains intact under retired eviction ([#1335](https://github.com/layervai/qurl-integrations/issues/1335)) ([fa5b5aa](https://github.com/layervai/qurl-integrations/commit/fa5b5aa2c71f7fdcec14821a701335031eb49cd1))
* **cli:** reauthorize headless resources before serving ([#1387](https://github.com/layervai/qurl-integrations/issues/1387)) ([cdac5cd](https://github.com/layervai/qurl-integrations/commit/cdac5cd78531805b4e33d0bc6a7ee71651fd11ef))

## [2.2.0](https://github.com/layervai/qurl-integrations/compare/v2.1.1...v2.2.0) (2026-09-02)


### ⚠ BREAKING CHANGES

* **cli:** rename the resolve command to share (hard cutover) ([#1323](https://github.com/layervai/qurl-integrations/issues/1323))

### Features

* **cli:** rename the resolve command to share (hard cutover) ([#1323](https://github.com/layervai/qurl-integrations/issues/1323)) ([ae6a567](https://github.com/layervai/qurl-integrations/commit/ae6a567a4828da75bf3332fae39d31fb908eaddb))


### Bug Fixes

* **ci:** validate generated Homebrew archive templates ([#1317](https://github.com/layervai/qurl-integrations/issues/1317)) ([e60cb25](https://github.com/layervai/qurl-integrations/commit/e60cb25d89bbbf5623bf2ec875b8cc2ac339ae21))

## [2.1.1](https://github.com/layervai/qurl-integrations/compare/v2.1.0...v2.1.1) (2026-09-01)


### Bug Fixes

* **cli:** use UDP-only Connector control plane ([#1312](https://github.com/layervai/qurl-integrations/issues/1312)) ([748f80c](https://github.com/layervai/qurl-integrations/commit/748f80c0a3f57298cf2449410a75423a88028a42))

## [2.1.0](https://github.com/layervai/qurl-integrations/compare/v2.0.3...v2.1.0) (2026-09-01)


### Features

* **cli:** ship registered CRID lifecycle ([#1279](https://github.com/layervai/qurl-integrations/issues/1279)) ([528695b](https://github.com/layervai/qurl-integrations/commit/528695bb8fe2e8418abb4f3c566719473bda3192))


### Bug Fixes

* **cli:** carry qv2 session bearer to content ([#1303](https://github.com/layervai/qurl-integrations/issues/1303)) ([502a0a3](https://github.com/layervai/qurl-integrations/commit/502a0a3cfe5f8cc43aff04924bb1670b54d4cb95))
* **cli:** classify transient access denials ([#1301](https://github.com/layervai/qurl-integrations/issues/1301)) ([f88c71f](https://github.com/layervai/qurl-integrations/commit/f88c71f1e7874c7300306a4c90c6a9ae3f6fce20))
* **cli:** complete packaged lifecycle journey ([#1296](https://github.com/layervai/qurl-integrations/issues/1296)) ([265d79b](https://github.com/layervai/qurl-integrations/commit/265d79b9b8fcbfa3b6835271a318936e62796009))
* **cli:** harden packaged lifecycle journey ([#1294](https://github.com/layervai/qurl-integrations/issues/1294)) ([dba10e9](https://github.com/layervai/qurl-integrations/commit/dba10e947eb3fc8b51ffd9a84f28069da134b796))
* **cli:** permit fail-closed dark releases ([#1300](https://github.com/layervai/qurl-integrations/issues/1300)) ([2c728e1](https://github.com/layervai/qurl-integrations/commit/2c728e1d7f6cf6f8d147167d97ba907c0e2fecaa))
* **cli:** preserve actionable lifecycle failures ([#1298](https://github.com/layervai/qurl-integrations/issues/1298)) ([ffd119b](https://github.com/layervai/qurl-integrations/commit/ffd119b018eeaf53cf957afa1e9b6dc7b6aeb59f))
* **cli:** repair packaged customer journey ([#1293](https://github.com/layervai/qurl-integrations/issues/1293)) ([8787051](https://github.com/layervai/qurl-integrations/commit/8787051bd37bf245e00adba1c149d67674200060))
* **cli:** use native UDP for Connector sessions ([#1308](https://github.com/layervai/qurl-integrations/issues/1308)) ([bb67fac](https://github.com/layervai/qurl-integrations/commit/bb67fac42dbc66d8780e2de317e9f108b25df601))
* **cli:** stabilize packaged CRID customer journey ([#1297](https://github.com/layervai/qurl-integrations/issues/1297)) ([db24f49](https://github.com/layervai/qurl-integrations/commit/db24f494a38d6bd4689a5e4dbbfd65f15cb9f66f))

## [2.0.3](https://github.com/layervai/qurl-integrations/compare/v2.0.2...v2.0.3) (2026-08-26)


### Bug Fixes

* **cli:** recover revoked Connector identity ([#1276](https://github.com/layervai/qurl-integrations/issues/1276)) ([aeb1eea](https://github.com/layervai/qurl-integrations/commit/aeb1eea0b696ab4bb19a7d3da7c65b98b1ca5c2c))
* **cli:** report status for remote URL resources ([#1274](https://github.com/layervai/qurl-integrations/issues/1274)) ([21c2474](https://github.com/layervai/qurl-integrations/commit/21c2474160e054a2f64651eb3d30351524aaac7b))

## [2.0.2](https://github.com/layervai/qurl-integrations/compare/v2.0.1...v2.0.2) (2026-08-26)


### Bug Fixes

* **cli:** bind and validate CRID lifecycle continuity ([#1272](https://github.com/layervai/qurl-integrations/issues/1272)) ([6d25194](https://github.com/layervai/qurl-integrations/commit/6d25194d824a9dcf8e1b7d5748d30909dd47dd9e))

## [2.0.1](https://github.com/layervai/qurl-integrations/compare/v2.0.0...v2.0.1) (2026-08-26)


### Bug Fixes

* **cli:** pin qurl-go and stabilize release smoke ([#1270](https://github.com/layervai/qurl-integrations/issues/1270)) ([8243c04](https://github.com/layervai/qurl-integrations/commit/8243c04cd967a112c2883d1e5b23ead93491fb21))

## [2.0.0](https://github.com/layervai/qurl-integrations/compare/v1.8.0...v2.0.0) (2026-08-26)


### ⚠ BREAKING CHANGES

* **cli:** ship CRID lifecycle commands ([#1266](https://github.com/layervai/qurl-integrations/issues/1266))

### Features

* **cli:** ship CRID lifecycle commands ([#1266](https://github.com/layervai/qurl-integrations/issues/1266)) ([16916c9](https://github.com/layervai/qurl-integrations/commit/16916c94937b36a63a8022946d64e7ce47053016))

## [1.8.0](https://github.com/layervai/qurl-integrations/compare/v1.7.0...v1.8.0) (2026-08-25)


### Features

* **cli:** add isolated lifecycle validation authority ([#1256](https://github.com/layervai/qurl-integrations/issues/1256)) ([7a1b061](https://github.com/layervai/qurl-integrations/commit/7a1b0613d527de8924c59f72aed91fc8a08fb190))
* **cli:** stabilize lifecycle validation with fixed test identities ([#1259](https://github.com/layervai/qurl-integrations/issues/1259)) ([78b0254](https://github.com/layervai/qurl-integrations/commit/78b025404be1d52e9fe9144a28812b71dcd80b96))

## [1.7.0](https://github.com/layervai/qurl-integrations/compare/v1.6.2...v1.7.0) (2026-08-21)


### Features

* **cli:** resolve Connector resources through the qURL platform ([79c7358](https://github.com/layervai/qurl-integrations/commit/79c735821c64dd7ce2f0590a8258ada8cc2e5402))


### Bug Fixes

* **cli:** bind Connector validation to its deployment ([#1242](https://github.com/layervai/qurl-integrations/issues/1242)) ([13cde81](https://github.com/layervai/qurl-integrations/commit/13cde8130a06fd0e212db1b345559daec8bb3d5e))
* **cli:** pin Connector validation to the trusted platform endpoint ([#1243](https://github.com/layervai/qurl-integrations/issues/1243)) ([f39ac2e](https://github.com/layervai/qurl-integrations/commit/f39ac2ed477e9f33dc83b075447e6e5f4742655e))

## [1.6.2](https://github.com/layervai/qurl-integrations/compare/v1.6.1...v1.6.2) (2026-08-20)


### Bug Fixes

* **cli:** route qv2t1 links through secure opener ([#1238](https://github.com/layervai/qurl-integrations/issues/1238)) ([e24091e](https://github.com/layervai/qurl-integrations/commit/e24091e076b543b2b6dcb7ec56e36dc8d5b3ac30))

## [1.6.1](https://github.com/layervai/qurl-integrations/compare/v1.6.0...v1.6.1) (2026-08-20)


### Bug Fixes

* **cli:** recover orphaned assignment refresh state ([#1236](https://github.com/layervai/qurl-integrations/issues/1236)) ([1ae4e5e](https://github.com/layervai/qurl-integrations/commit/1ae4e5e9e0434fcc137b75ee608716020b5eac3a))

## [1.6.0](https://github.com/layervai/qurl-integrations/compare/v1.5.0...v1.6.0) (2026-08-20)


### Features

* **cli:** publish local apps with one command ([#1192](https://github.com/layervai/qurl-integrations/issues/1192)) ([46ec229](https://github.com/layervai/qurl-integrations/commit/46ec229b200f2afc089b449367ab404acacf2351))


### Bug Fixes

* **cli:** attach the redial guards to the method that actually dials ([#1186](https://github.com/layervai/qurl-integrations/issues/1186)) ([f961226](https://github.com/layervai/qurl-integrations/commit/f9612261f85cf983832af6b332f58f8928f49f7d))
* **cli:** bound and explain a Connector tunnel that cannot stay up ([#1172](https://github.com/layervai/qurl-integrations/issues/1172)) ([6b6a5b0](https://github.com/layervai/qurl-integrations/commit/6b6a5b0356e1fbbb2881af3c7a186c3e4b31b595))
* **cli:** match the fork's QUIC casing in TLSEnabled, and mark three mirrors ([#1226](https://github.com/layervai/qurl-integrations/issues/1226)) ([e050a82](https://github.com/layervai/qurl-integrations/commit/e050a828cf7b61e013f78f12bf5d8a8c2f0c664b))

## [1.5.0](https://github.com/layervai/qurl-integrations/compare/v1.4.0...v1.5.0) (2026-08-19)


### Features

* **cli:** surface list-row description, type and tags in JSON output ([#1165](https://github.com/layervai/qurl-integrations/issues/1165)) ([76f33bd](https://github.com/layervai/qurl-integrations/commit/76f33bd09423df1a1c14827049f8e2ff56d0dab9))

## [1.4.0](https://github.com/layervai/qurl-integrations/compare/v1.3.0...v1.4.0) (2026-08-19)


### Features

* **cli:** log the Connector's CRID as a structured event ([#1163](https://github.com/layervai/qurl-integrations/issues/1163)) ([a3fed6a](https://github.com/layervai/qurl-integrations/commit/a3fed6a7f564094f5b57cb441aa5d9f8b97e4794))

## [1.3.0](https://github.com/layervai/qurl-integrations/compare/v1.2.0...v1.3.0) (2026-08-19)


### Features

* **cli:** print the Connector's CRID when it starts serving ([#1160](https://github.com/layervai/qurl-integrations/issues/1160)) ([383dc63](https://github.com/layervai/qurl-integrations/commit/383dc638c5eee313bfe2a976ae04eb5ac5759246))

## [1.2.0](https://github.com/layervai/qurl-integrations/compare/v1.1.0...v1.2.0) (2026-08-19)


### Features

* **cli:** adopt the customer term ID for the Connector run surface ([#1139](https://github.com/layervai/qurl-integrations/issues/1139)) ([d41b1fb](https://github.com/layervai/qurl-integrations/commit/d41b1fb8dc53ebf90a0a941e7dba99672a51a5d2))


### Bug Fixes

* **cli:** download target content through the platform access flow ([#1159](https://github.com/layervai/qurl-integrations/issues/1159)) ([f99bb13](https://github.com/layervai/qurl-integrations/commit/f99bb13af5db44aa7a331db3de583850e97ac40b))
* **cli:** speak customer language for Connector enrollment failures ([#1153](https://github.com/layervai/qurl-integrations/issues/1153)) ([37a38bf](https://github.com/layervai/qurl-integrations/commit/37a38bfdaee2baba4acd7e841361a2f54d357738))
* **cli:** tell the truth about republishing an already-published URL ([#1150](https://github.com/layervai/qurl-integrations/issues/1150)) ([be5f228](https://github.com/layervai/qurl-integrations/commit/be5f2288fd3d3d5ca29f72f78747c88f65dc0e79))

## [1.1.0](https://github.com/layervai/qurl-integrations/compare/v1.0.0...v1.1.0) (2026-08-18)


### Features

* **cli:** add the local Connector session supervisor ([#1127](https://github.com/layervai/qurl-integrations/issues/1127)) ([047e1e5](https://github.com/layervai/qurl-integrations/commit/047e1e512f19f5f7fd76ab46a7d30de3359facd7))
* **cli:** qurl connector run — serve a local app through the qURL platform ([#1130](https://github.com/layervai/qurl-integrations/issues/1130)) ([dcc40ee](https://github.com/layervai/qurl-integrations/commit/dcc40eeb3ef1006ec99814dc3c0dfedb0cfcf859))


### Bug Fixes

* **cli:** render the invalid refresh-mode sentinel in customer language ([#1131](https://github.com/layervai/qurl-integrations/issues/1131)) ([a06abef](https://github.com/layervai/qurl-integrations/commit/a06abef5c31a68d1fa0ea146d3fcc22d8fd28d25))

## [1.0.0](https://github.com/layervai/qurl-integrations/compare/v0.1.0...v1.0.0) (2026-08-18)


### ⚠ BREAKING CHANGES

* **cli:** crid-native v2 command tree replacing the token-era cli ([#1118](https://github.com/layervai/qurl-integrations/issues/1118))

### Features

* **cli:** add enter command for qv2 portal links ([#914](https://github.com/layervai/qurl-integrations/issues/914)) ([76b320c](https://github.com/layervai/qurl-integrations/commit/76b320ce2f5f034fbc5c95a379cc77359f8bae7d))
* **cli:** crid-native v2 command tree replacing the token-era cli ([#1118](https://github.com/layervai/qurl-integrations/issues/1118)) ([46be7d7](https://github.com/layervai/qurl-integrations/commit/46be7d7b5f0cb317946f861ef535f22ae3312f05))
* **cli:** os-keyring credential storage and the real login, logout, and whoami ([#1121](https://github.com/layervai/qurl-integrations/issues/1121)) ([44a2683](https://github.com/layervai/qurl-integrations/commit/44a26837db2ba7dbad8ae8c6cfa1f4eed7b7e29c))
* **cli:** port qURL Connector glue into internal connector packages ([#1124](https://github.com/layervai/qurl-integrations/issues/1124)) ([12f5c49](https://github.com/layervai/qurl-integrations/commit/12f5c49d2af086e4d4df356d6ec561d6fbd49ed6))
* **cli:** the real qurl get — verified browser-open and file download ([#1123](https://github.com/layervai/qurl-integrations/issues/1123)) ([93978c9](https://github.com/layervai/qurl-integrations/commit/93978c936488cd53c0767391c4f8a78d1b02875d))


### Bug Fixes

* **shared:** client.Create uses /v1/qurls (plural), not /v1/qurl ([#176](https://github.com/layervai/qurl-integrations/issues/176)) ([1538f16](https://github.com/layervai/qurl-integrations/commit/1538f169458c4f3435b5dc4299041ac5a4d86bcd))
* **shared:** send the qURL label field on create (was description) ([#632](https://github.com/layervai/qurl-integrations/issues/632)) ([2c78a81](https://github.com/layervai/qurl-integrations/commit/2c78a81924de4f158b37a197a2727889a3ae2608))
* **slack:** support public resource IDs ([#954](https://github.com/layervai/qurl-integrations/issues/954)) ([fc11fb5](https://github.com/layervai/qurl-integrations/commit/fc11fb58e1f0703dcaf923f4a6cc83d1049a2836))
