# Changelog

## [0.2.18](https://github.com/layervai/qurl-integrations/compare/discord-v0.2.17...discord-v0.2.18) (2027-01-02)


### Bug Fixes

* **discord:** require fresh signed webhook attempts ([#2291](https://github.com/layervai/qurl-integrations/issues/2291)) ([7f085cb](https://github.com/layervai/qurl-integrations/commit/7f085cb34cd79f0b33c3348cfda8ed6e50664deb))

## [0.2.17](https://github.com/layervai/qurl-integrations/compare/discord-v0.2.16...discord-v0.2.17) (2027-01-01)


### Bug Fixes

* **discord:** drop redundant webhook state and unused test binding ([#2287](https://github.com/layervai/qurl-integrations/issues/2287)) ([702fdcf](https://github.com/layervai/qurl-integrations/commit/702fdcf824f327c43e74248d43f8ef8224be81a4))

## [0.2.16](https://github.com/layervai/qurl-integrations/compare/discord-v0.2.15...discord-v0.2.16) (2027-01-01)


### Bug Fixes

* **discord:** protect reclaim ledgers and smoke test files ([#2281](https://github.com/layervai/qurl-integrations/issues/2281)) ([62d5d45](https://github.com/layervai/qurl-integrations/commit/62d5d4590b8b92e451bd13a2a472885b0b0fd1c4))

## [0.2.15](https://github.com/layervai/qurl-integrations/compare/discord-v0.2.14...discord-v0.2.15) (2027-01-01)


### Bug Fixes

* **deps:** patch glob and minimatch for Discord and offline tests ([#2273](https://github.com/layervai/qurl-integrations/issues/2273)) ([e55d867](https://github.com/layervai/qurl-integrations/commit/e55d86722843123c8ace15871c1a7e0de6361967))

## [0.2.14](https://github.com/layervai/qurl-integrations/compare/discord-v0.2.13...discord-v0.2.14) (2027-01-01)

### Bug Fixes

* Update ws to 8.23.4 to prevent memory exhaustion and refresh bot dependencies. ([#2267](https://github.com/layervai/qurl-integrations/pull/2267))

## [0.2.13](https://github.com/layervai/qurl-integrations/compare/discord-v0.2.12...discord-v0.2.13) (2026-12-21)


### Features

* verify issued links before Discord, Teams and Gmail delivery ([#2231](https://github.com/layervai/qurl-integrations/issues/2231)) ([0eb5828](https://github.com/layervai/qurl-integrations/commit/0eb5828e8f6acf10a8032bbc9f423b2cb0b20d4b))

## [0.2.12](https://github.com/layervai/qurl-integrations/compare/discord-v0.2.11...discord-v0.2.12) (2026-12-20)


### Bug Fixes

* **discord:** keep the Lambda registrar independent of bot packages ([#2216](https://github.com/layervai/qurl-integrations/issues/2216)) ([4acf375](https://github.com/layervai/qurl-integrations/commit/4acf375e5b86bf955d0ac61af01a7687f473ce93))

## [0.2.11](https://github.com/layervai/qurl-integrations/compare/discord-v0.2.10...discord-v0.2.11) (2026-12-19)


### Bug Fixes

* **discord:** require hybrid TLS for API and connector requests ([#2213](https://github.com/layervai/qurl-integrations/issues/2213)) ([536bb17](https://github.com/layervai/qurl-integrations/commit/536bb179797bea7d75be754fc47521a92060d0be))

## [0.2.10](https://github.com/layervai/qurl-integrations/compare/discord-v0.2.9...discord-v0.2.10) (2026-12-15)


### Bug Fixes

* **discord:** select the tunnel owner for detect mints and receipts ([#2191](https://github.com/layervai/qurl-integrations/issues/2191)) ([03b63e4](https://github.com/layervai/qurl-integrations/commit/03b63e42101813d9c3fedc50073e22872a623c3a))

## [0.2.9](https://github.com/layervai/qurl-integrations/compare/discord-v0.2.8...discord-v0.2.9) (2026-12-15)


### Features

* **discord:** add sandbox mint-failure audit canary ([#1609](https://github.com/layervai/qurl-integrations/issues/1609)) ([d03e03a](https://github.com/layervai/qurl-integrations/commit/d03e03a092ded45de4acd4c59949d5858bed2465))
* **discord:** audit guild config deletion and key replacement ([#1916](https://github.com/layervai/qurl-integrations/issues/1916)) ([663207e](https://github.com/layervai/qurl-integrations/commit/663207e4bbd027f6fc5cc0661b81e3d6e9087732)), closes [#1455](https://github.com/layervai/qurl-integrations/issues/1455)
* **discord:** audit typed mass mention decisions ([#1911](https://github.com/layervai/qurl-integrations/issues/1911)) ([d41a387](https://github.com/layervai/qurl-integrations/commit/d41a38772efeaf3230f9be722637e0a94a82d71a))
* **discord:** audit upload capacity refusals at both gates ([#1915](https://github.com/layervai/qurl-integrations/issues/1915)) ([6be1eb1](https://github.com/layervai/qurl-integrations/commit/6be1eb196e93178fc1e42eb4c7b4544f2f951393)), closes [#317](https://github.com/layervai/qurl-integrations/issues/317)
* **discord:** emit gateway coordination audit counters ([#1932](https://github.com/layervai/qurl-integrations/issues/1932)) ([632ed80](https://github.com/layervai/qurl-integrations/commit/632ed8067a3c19ed493aa97eca08d26c48c0124f))
* **discord:** strengthen delivery flows and checkpoint safety ([#1720](https://github.com/layervai/qurl-integrations/issues/1720)) ([a54cc47](https://github.com/layervai/qurl-integrations/commit/a54cc4782bd3823cd2eeb219dbb19dbdd2cbfa0f))


### Bug Fixes

* **discord:** align local schema and patch ws ([#2137](https://github.com/layervai/qurl-integrations/issues/2137)) ([833c331](https://github.com/layervai/qurl-integrations/commit/833c33182fe475e24caf302fca05b903c55e6849))
* **discord:** audit failed send record writes ([#1748](https://github.com/layervai/qurl-integrations/issues/1748)) ([a56e4ee](https://github.com/layervai/qurl-integrations/commit/a56e4ee5f9fff5db205c34ed63bf1edf1554e20a))
* **discord:** audit missing connector resource identities ([#1751](https://github.com/layervai/qurl-integrations/issues/1751)) ([c2715b5](https://github.com/layervai/qurl-integrations/commit/c2715b56fdc84e8cc665a8a6e6f99c26e8ebc189))
* **discord:** bind setup to a fresh durable owner identity ([#1676](https://github.com/layervai/qurl-integrations/issues/1676)) ([7db51ce](https://github.com/layervai/qurl-integrations/commit/7db51ce1d4a8201e1f5b0ee7732aa10af6d2417a))
* **discord:** cap text recipients after bot resolution ([#1922](https://github.com/layervai/qurl-integrations/issues/1922)) ([57ce72d](https://github.com/layervai/qurl-integrations/commit/57ce72dc5e2ef22980cc9d771bcb2f70f202382b)), closes [#304](https://github.com/layervai/qurl-integrations/issues/304)
* **discord:** correlate admin changes with setup sessions ([#1905](https://github.com/layervai/qurl-integrations/issues/1905)) ([04ebaf6](https://github.com/layervai/qurl-integrations/commit/04ebaf62e5761f81797a62016f50b2fba36df48d))
* **discord:** enforce viewer and mint session timer bounds ([#1646](https://github.com/layervai/qurl-integrations/issues/1646)) ([d13bb32](https://github.com/layervai/qurl-integrations/commit/d13bb32e9301688fdbefc7da60ce59f64025546d))
* **discord:** explain Connector upload size rejections ([#1906](https://github.com/layervai/qurl-integrations/issues/1906)) ([a2a1caa](https://github.com/layervai/qurl-integrations/commit/a2a1caaa1b19aebd23fa8510b44d00ada4b69a36))
* **discord:** fail standby readiness when leader ticks stop ([#1791](https://github.com/layervai/qurl-integrations/issues/1791)) ([e577712](https://github.com/layervai/qurl-integrations/commit/e5777122da82c1c5fd9b043e1b9b33c768f1600f))
* **discord:** fence send creation and recipient writes against revocation ([#1965](https://github.com/layervai/qurl-integrations/issues/1965)) ([a6e504e](https://github.com/layervai/qurl-integrations/commit/a6e504e3b00cc95c7db290fb40ba138c641e846a))
* **discord:** harden logs and command safeguards ([#1683](https://github.com/layervai/qurl-integrations/issues/1683)) ([1c287b8](https://github.com/layervai/qurl-integrations/commit/1c287b88cd168ff42163600f2c4b16b5f679329e))
* **discord:** isolate unknown webhook owner rate limits ([#1931](https://github.com/layervai/qurl-integrations/issues/1931)) ([97e86fa](https://github.com/layervai/qurl-integrations/commit/97e86fa647403884d7de99bec47cea86398ee0e2))
* **discord:** keep install browser secrets out of OAuth state URLs ([#1958](https://github.com/layervai/qurl-integrations/issues/1958)) ([cca253b](https://github.com/layervai/qurl-integrations/commit/cca253b22648bb6a6252a4ffcd627eaa149dc43f))
* **discord:** keep resume checkpoints behind queue publication ([#1871](https://github.com/layervai/qurl-integrations/issues/1871)) ([69e0e40](https://github.com/layervai/qurl-integrations/commit/69e0e400ccb99c3695495cbd439852221509a908))
* **discord:** persist verified guild owner bindings atomically ([#2105](https://github.com/layervai/qurl-integrations/issues/2105)) ([4af59e4](https://github.com/layervai/qurl-integrations/commit/4af59e497919566c4f6dd5d575f0cbbef023484f))
* **discord:** prepare guild history writes and guarded backfill ([#1928](https://github.com/layervai/qurl-integrations/issues/1928)) ([5eb1eb4](https://github.com/layervai/qurl-integrations/commit/5eb1eb47627b9cf799d1f8033b3e8c153ec2c6c2))
* **discord:** preserve connector callbacks across bot owner cutover ([#2109](https://github.com/layervai/qurl-integrations/issues/2109)) ([844f056](https://github.com/layervai/qurl-integrations/commit/844f056dceb6a05b58934eba8ba14f9770922e6d))
* **discord:** recover expired sibling flows safely ([#1703](https://github.com/layervai/qurl-integrations/issues/1703)) ([0d6de62](https://github.com/layervai/qurl-integrations/commit/0d6de623e393ec6a8c323a3bf15fc5fa135af803))
* **discord:** recover notes from superseded send flows ([#1917](https://github.com/layervai/qurl-integrations/issues/1917)) ([5ad99ff](https://github.com/layervai/qurl-integrations/commit/5ad99ff0c05d1b51ba3adda303f776cbfb262c9e))
* **discord:** register commands after resumed gateway boot ([#2123](https://github.com/layervai/qurl-integrations/issues/2123)) ([45e6458](https://github.com/layervai/qurl-integrations/commit/45e6458f6b151024daddee4ab0a8b3b7ec370ce2))
* **discord:** report send validation failures together ([#1754](https://github.com/layervai/qurl-integrations/issues/1754)) ([392075d](https://github.com/layervai/qurl-integrations/commit/392075d50dcc430ff0eec65407c04e8046e4222f))
* **discord:** require encryption for guild API keys ([#2038](https://github.com/layervai/qurl-integrations/issues/2038)) ([88a99af](https://github.com/layervai/qurl-integrations/commit/88a99aff8515075dfaeace42cf82d5efad843e7b))
* **discord:** require explicit webhook retirement before cross-host cleanup ([#1962](https://github.com/layervai/qurl-integrations/issues/1962)) ([921d10b](https://github.com/layervai/qurl-integrations/commit/921d10ba3bab80cf1324a83fc712bf9e281f6b14))
* **discord:** reserve recipient capacity across collectors ([#1826](https://github.com/layervai/qurl-integrations/issues/1826)) ([e33c654](https://github.com/layervai/qurl-integrations/commit/e33c654f53fd3797098d4c989370cdd08b4b9225))
* **discord:** retain fatal status during shutdown races ([#1961](https://github.com/layervai/qurl-integrations/issues/1961)) ([73db9e7](https://github.com/layervai/qurl-integrations/commit/73db9e7be6abaadb7552bba644ba62111247af77))
* **discord:** retain safe status diagnostics after transport redaction ([#1959](https://github.com/layervai/qurl-integrations/issues/1959)) ([607dc1e](https://github.com/layervai/qurl-integrations/commit/607dc1e696ae6a5e6f225c2e9db62b915eaf9c93))
* **discord:** reuse uploads across recipient mint batches ([#1531](https://github.com/layervai/qurl-integrations/issues/1531)) ([52648ee](https://github.com/layervai/qurl-integrations/commit/52648ee31675e9eafcd0a231220243bf4a011a2e))
* **discord:** send a public name when creating one-time links ([#2000](https://github.com/layervai/qurl-integrations/issues/2000)) ([599bd8f](https://github.com/layervai/qurl-integrations/commit/599bd8f6306cabb64d42f64cf7314a556c4dee7e))
* **discord:** show partial member-cache counts for [@everyone](https://github.com/everyone) ([#1909](https://github.com/layervai/qurl-integrations/issues/1909)) ([bcc1720](https://github.com/layervai/qurl-integrations/commit/bcc1720fc844efe8d37d6a70b510b639e2ef5c1d)), closes [#327](https://github.com/layervai/qurl-integrations/issues/327)
* **discord:** suppress guild counts after gateway disconnect ([#1960](https://github.com/layervai/qurl-integrations/issues/1960)) ([985dfa9](https://github.com/layervai/qurl-integrations/commit/985dfa9aa3093945fbc37ced0733884a3ea0e299))
* **discord:** use SDK 4.3.1 for native cookie proof ([#2107](https://github.com/layervai/qurl-integrations/issues/2107)) ([411b5c4](https://github.com/layervai/qurl-integrations/commit/411b5c4f8738eddb1e576934a4e9ff15617119f0))
* **discord:** validate and pin trusted proxy hops ([#1753](https://github.com/layervai/qurl-integrations/issues/1753)) ([e723ff8](https://github.com/layervai/qurl-integrations/commit/e723ff88534637d800b7071175b6e81e760223d9))
* **discord:** validate secrets and bound gateway recovery ([#1723](https://github.com/layervai/qurl-integrations/issues/1723)) ([abcbac7](https://github.com/layervai/qurl-integrations/commit/abcbac7cdf000c7778e9fccdede8a6e56e38d340))
* **discord:** write canonical recipients after reader fleet adoption ([#1861](https://github.com/layervai/qurl-integrations/issues/1861)) ([4c4beef](https://github.com/layervai/qurl-integrations/commit/4c4beefdfecabe42dd303c76db61ddf46fd78310))
* harden Discord and shared Go log privacy ([#1914](https://github.com/layervai/qurl-integrations/issues/1914)) ([ba8d838](https://github.com/layervai/qurl-integrations/commit/ba8d838092a274e5604db1b7c5bb27d01b84716d))
* remove concrete non-production hostname defaults ([#1829](https://github.com/layervai/qurl-integrations/issues/1829)) ([c98952e](https://github.com/layervai/qurl-integrations/commit/c98952e31bfbd4f04fcb22e40bed7ae4e7161dbc))
* **slack:** prevent concurrent setup key overwrites ([#1881](https://github.com/layervai/qurl-integrations/issues/1881)) ([5e5efdb](https://github.com/layervai/qurl-integrations/commit/5e5efdb1f0a48da477a8f8bf112511f69c8592ef))

## [0.2.8](https://github.com/layervai/qurl-integrations/compare/discord-v0.2.7...discord-v0.2.8) (2026-09-29)


### Bug Fixes

* **discord:** retain owned detector child before smoke admission ([#1529](https://github.com/layervai/qurl-integrations/issues/1529)) ([95db70b](https://github.com/layervai/qurl-integrations/commit/95db70bf49972044b64b2563944001ce253b8e1d))

## [0.2.7](https://github.com/layervai/qurl-integrations/compare/discord-v0.2.6...discord-v0.2.7) (2026-09-28)


### Features

* **discord:** add secure customer install with setup re-auth and default webhook reuse ([#1333](https://github.com/layervai/qurl-integrations/issues/1333)) ([5d6d8e8](https://github.com/layervai/qurl-integrations/commit/5d6d8e8c240486e6575aa1478ea873d0a5f2c158))
* **discord:** audit setup administrator changes ([#850](https://github.com/layervai/qurl-integrations/issues/850)) ([5e156a6](https://github.com/layervai/qurl-integrations/commit/5e156a678beb037b53bdf0c941553c1e1f2e0bee))


### Bug Fixes

* **discord:** enforce identify budget at send boundary ([#1345](https://github.com/layervai/qurl-integrations/issues/1345)) ([1028c5c](https://github.com/layervai/qurl-integrations/commit/1028c5cecf8d8b6c07355084389b8247075279af))
* **discord:** name upstream qURL create failures on connector upload ([#1533](https://github.com/layervai/qurl-integrations/issues/1533)) ([6ae3c38](https://github.com/layervai/qurl-integrations/commit/6ae3c38a261a09e12dacfddbbe33863588df537f))
* **discord:** never reuse the seed sentinel as a webhook secret ([#1353](https://github.com/layervai/qurl-integrations/issues/1353)) ([1eac407](https://github.com/layervai/qurl-integrations/commit/1eac407f108b861c6197b792e8c2461462a55ad4))
* **discord:** restore shim gateway metrics ([#1342](https://github.com/layervai/qurl-integrations/issues/1342)) ([fa6578f](https://github.com/layervai/qurl-integrations/commit/fa6578f89dbb10a5bca5714d2df609aae67daf55))
* **discord:** revoke watermarked children and adopt SDK 2.x ([#1472](https://github.com/layervai/qurl-integrations/issues/1472)) ([0fccdd1](https://github.com/layervai/qurl-integrations/commit/0fccdd1220993ebb2aa9fae1d7016dabde5773e5))
* **discord:** verify the stored key with GET /v1/me in /qurl status ([#1367](https://github.com/layervai/qurl-integrations/issues/1367)) ([82c6d3d](https://github.com/layervai/qurl-integrations/commit/82c6d3d2efcbaa46f3b3f96b7727604612093123))

## [0.2.6](https://github.com/layervai/qurl-integrations/compare/discord-v0.2.5...discord-v0.2.6) (2026-09-11)


### Bug Fixes

* **discord:** sign the guild path for watermark detection ([#1436](https://github.com/layervai/qurl-integrations/issues/1436)) ([915254d](https://github.com/layervai/qurl-integrations/commit/915254d3b311b1f92d7377ccd3fa8f590e5b4bbc))

## [0.2.5](https://github.com/layervai/qurl-integrations/compare/discord-v0.2.4...discord-v0.2.5) (2026-09-07)


### Bug Fixes

* **discord:** open detect portals with the native TypeScript SDK ([#1413](https://github.com/layervai/qurl-integrations/issues/1413)) ([8a2badd](https://github.com/layervai/qurl-integrations/commit/8a2badd0a322faf3a6ecd8f6f459bb7afbf6d21c))
* **discord:** stop duplicate send supersession ([#1395](https://github.com/layervai/qurl-integrations/issues/1395)) ([562dc71](https://github.com/layervai/qurl-integrations/commit/562dc715fe49689543f6c0837844f262e67d0cff))

## [0.2.4](https://github.com/layervai/qurl-integrations/compare/discord-v0.2.3...discord-v0.2.4) (2026-09-05)


### Bug Fixes

* **discord:** correct /qurl detect host pin for public-key resource IDs ([#1369](https://github.com/layervai/qurl-integrations/issues/1369)) ([5aed849](https://github.com/layervai/qurl-integrations/commit/5aed849067f30ebb82abb730776ba44704bbd50d))
* **discord:** deliver long qv2 links without buttons ([#1386](https://github.com/layervai/qurl-integrations/issues/1386)) ([e8d0b3e](https://github.com/layervai/qurl-integrations/commit/e8d0b3eaa65217dec27c7590a7894805ddd1390c))
* **discord:** hide unavailable install CTA in help ([#1338](https://github.com/layervai/qurl-integrations/issues/1338)) ([2b27f3a](https://github.com/layervai/qurl-integrations/commit/2b27f3aadf91e0dc3918873eb34787d00a0cd077))
* **discord:** keep failed revokes retryable ([#1340](https://github.com/layervai/qurl-integrations/issues/1340)) ([9f5b8e0](https://github.com/layervai/qurl-integrations/commit/9f5b8e049564737324bfbc45c1d1bd4de47ef048))
* **discord:** keep qURL access links out of logs ([#1344](https://github.com/layervai/qurl-integrations/issues/1344)) ([fb7638c](https://github.com/layervai/qurl-integrations/commit/fb7638c6a49f5300e5469d53f24398d8736743b6))
* **discord:** match OAuth copy to enabled commands ([#1332](https://github.com/layervai/qurl-integrations/issues/1332)) ([b9ffefa](https://github.com/layervai/qurl-integrations/commit/b9ffefa8614912cd1cb20258d33b2b2976feea93))
* **discord:** redact qURL resource paths ([#1350](https://github.com/layervai/qurl-integrations/issues/1350)) ([4f943a3](https://github.com/layervai/qurl-integrations/commit/4f943a36469cd6976ed93584794dca38b141af2f))
* **discord:** restrict commands to guild context ([#1339](https://github.com/layervai/qurl-integrations/issues/1339)) ([ef7c6cb](https://github.com/layervai/qurl-integrations/commit/ef7c6cb885fecf7803e0fe419e245a8227cfb40c))
* **discord:** revoke through the resource endpoint ([#1351](https://github.com/layervai/qurl-integrations/issues/1351)) ([851f680](https://github.com/layervai/qurl-integrations/commit/851f68097c299fe6db8dccbde8b49d613bf6ecb9))

## [0.2.3](https://github.com/layervai/qurl-integrations/compare/discord-v0.2.2...discord-v0.2.3) (2026-08-20)


### Bug Fixes

* **discord:** bound a load-test round by --duration, not just the gaps between ([#1200](https://github.com/layervai/qurl-integrations/issues/1200)) ([dad9b40](https://github.com/layervai/qurl-integrations/commit/dad9b40615e3066ff52b169fad382d79b3eec5f6))
* **discord:** give the load test its re-upload leg ([#1173](https://github.com/layervai/qurl-integrations/issues/1173)) ([a68c5dd](https://github.com/layervai/qurl-integrations/commit/a68c5ddaf1d70e7b72e2b83f8a8d109fc8039268))
* **discord:** make load-test resources reclaimable ([#1161](https://github.com/layervai/qurl-integrations/issues/1161)) ([178757e](https://github.com/layervai/qurl-integrations/commit/178757e8a3cc5c184e1d5210d64ce83056025b49))
* **discord:** point the reclaim refusal at &lt;tmpdir&gt;, not /tmp ([#1202](https://github.com/layervai/qurl-integrations/issues/1202)) ([c935657](https://github.com/layervai/qurl-integrations/commit/c935657a4f3d96c87cd23df1a92d596e1c230b03))
* **discord:** read every load-test flag through one argv parser ([#1174](https://github.com/layervai/qurl-integrations/issues/1174)) ([a6090fa](https://github.com/layervai/qurl-integrations/commit/a6090fae6fc1af238e11c6e72898f46e0ab1e576))
* **discord:** read the load test's numeric flags in either spelling ([#1175](https://github.com/layervai/qurl-integrations/issues/1175)) ([c7f0cde](https://github.com/layervai/qurl-integrations/commit/c7f0cdedd94d75e6272386ee24ac1f1d44ba375f))
* **discord:** refuse a value on the load test's boolean flags ([#1176](https://github.com/layervai/qurl-integrations/issues/1176)) ([1dab544](https://github.com/layervai/qurl-integrations/commit/1dab5449c8e04eb7cd74ead462361d7b5675ffb2))
* **discord:** refuse a whitespace-only --reclaim path at preflight ([#1205](https://github.com/layervai/qurl-integrations/issues/1205)) ([1b3522b](https://github.com/layervai/qurl-integrations/commit/1b3522b881a6b64d8c131308eae44ccad7e69c63))
* **discord:** refuse the load test's unknown arguments ([#1182](https://github.com/layervai/qurl-integrations/issues/1182)) ([8ca645a](https://github.com/layervai/qurl-integrations/commit/8ca645a8df12cce7410ea45adbc6917a2a67efe1))
* **discord:** repoint the boolean-flag static check at its reader ([#1184](https://github.com/layervai/qurl-integrations/issues/1184)) ([9412bc0](https://github.com/layervai/qurl-integrations/commit/9412bc0a5346bcc3d1f6712a54fee8accb453cff))
* **discord:** report load-test failures instead of hiding them ([#1170](https://github.com/layervai/qurl-integrations/issues/1170)) ([0a3da23](https://github.com/layervai/qurl-integrations/commit/0a3da23af57f02883d9aa662a7611368b38fec25))
* **discord:** stop the load test leaking a 1MB temp file per round ([#1177](https://github.com/layervai/qurl-integrations/issues/1177)) ([c90a447](https://github.com/layervai/qurl-integrations/commit/c90a447900a5168e76de4067dd86c576a5478e02))

## [0.2.2](https://github.com/layervai/qurl-integrations/compare/discord-v0.2.1...discord-v0.2.2) (2026-08-19)


### Bug Fixes

* **discord:** fail closed on unrecognized load-test targets ([#1164](https://github.com/layervai/qurl-integrations/issues/1164)) ([40e7464](https://github.com/layervai/qurl-integrations/commit/40e746477e6ad8a38f1cccc281c00b998f96db5a))
* **discord:** pass mintLinks its options object in the load test ([#1168](https://github.com/layervai/qurl-integrations/issues/1168)) ([3410bfb](https://github.com/layervai/qurl-integrations/commit/3410bfb9c81c9b3f54188c4cdb866097093364c6))

## [0.2.1](https://github.com/layervai/qurl-integrations/compare/discord-v0.2.0...discord-v0.2.1) (2026-08-19)


### Bug Fixes

* **shared:** stop sending undeclared fields on the qURL mint bodies ([#1144](https://github.com/layervai/qurl-integrations/issues/1144)) ([4c32536](https://github.com/layervai/qurl-integrations/commit/4c32536cb4e586f0d5c4989236a4bec1671916df))

## [0.2.0](https://github.com/layervai/qurl-integrations/compare/discord-v0.1.0...discord-v0.2.0) (2026-08-18)


### ⚠ BREAKING CHANGES

* **discord:** remove the OpenNHP mode concept from the bot ([#1051](https://github.com/layervai/qurl-integrations/issues/1051))

### Features

* **discord:** add [@everyone](https://github.com/everyone) button on /qurl file + /qurl map confirm card ([#371](https://github.com/layervai/qurl-integrations/issues/371)) ([8fa8d1b](https://github.com/layervai/qurl-integrations/commit/8fa8d1bdd772739fbbb17f4be1c6ec0ad0ce2603))
* **discord:** add /qurl detect — recipient attribution + % match, guild-scoped ([#823](https://github.com/layervai/qurl-integrations/issues/823)) ([58bb49c](https://github.com/layervai/qurl-integrations/commit/58bb49c65288ffe587949f0442af5dc0293a1568))
* **discord:** add /qurl file + /qurl map slash commands (7b.2) ([#301](https://github.com/layervai/qurl-integrations/issues/301)) ([3cb5767](https://github.com/layervai/qurl-integrations/commit/3cb5767b8bf44a5e29dec0e72956b62f7e77d5a2))
* **discord:** add recipient-parser module for /qurl file + /qurl map (7b.1) ([#299](https://github.com/layervai/qurl-integrations/issues/299)) ([ed389ea](https://github.com/layervai/qurl-integrations/commit/ed389ea6df84d39920397e15dcc91010db852fdf))
* **discord:** add SQS view-update push for sub-second view counter ([#474](https://github.com/layervai/qurl-integrations/issues/474)) ([e8bf25b](https://github.com/layervai/qurl-integrations/commit/e8bf25b3ab4fd56701d2419968f5c73a6ebcb2c6))
* **discord:** allow [@everyone](https://github.com/everyone) in /qurl file + /qurl map (gated on MENTION_EVERYONE) ([#323](https://github.com/layervai/qurl-integrations/issues/323)) ([94ce937](https://github.com/layervai/qurl-integrations/commit/94ce93765eb2629e7c794a6cd8c8b2e712b44c53))
* **discord:** allow self-send on /qurl file + /qurl map ([#322](https://github.com/layervai/qurl-integrations/issues/322)) ([f74a2e3](https://github.com/layervai/qurl-integrations/commit/f74a2e3abbe20a5dc6727cb68ef864b2acceea10))
* **discord:** audit-event observability on /qurl send link-creation failures ([#276](https://github.com/layervai/qurl-integrations/issues/276)) ([#627](https://github.com/layervai/qurl-integrations/issues/627)) ([084a7a1](https://github.com/layervai/qurl-integrations/commit/084a7a12f192b5b4bf8b6ff7d06b62f2b40816d1))
* **discord:** auto-recover from zombie WebSocket ([#208](https://github.com/layervai/qurl-integrations/issues/208)) ([01c583c](https://github.com/layervai/qurl-integrations/commit/01c583c490bff7ce3afb690afc8d42463d9d7bf3))
* **discord:** bind minimal /health on :3000 in gateway-only mode (addresses [#151](https://github.com/layervai/qurl-integrations/issues/151)) ([#193](https://github.com/layervai/qurl-integrations/issues/193)) ([d82b5c7](https://github.com/layervai/qurl-integrations/commit/d82b5c727886df803e9520586839e8aea4b62c57))
* **discord:** cap in-flight handler dispatches in event consumer ([#388](https://github.com/layervai/qurl-integrations/issues/388)) ([#389](https://github.com/layervai/qurl-integrations/issues/389)) ([62395db](https://github.com/layervai/qurl-integrations/commit/62395dba27a87e9207fbfdda8cce71edbf45fbc0))
* **discord:** convert /qurl revoke to flow_state harness ([#256](https://github.com/layervai/qurl-integrations/issues/256)) ([0dba33b](https://github.com/layervai/qurl-integrations/commit/0dba33babde5b01312526abc99bb06d0825ad1b7))
* **discord:** convert /qurl setup legacy modal-paste to flow_state ([#271](https://github.com/layervai/qurl-integrations/issues/271)) ([2f2f397](https://github.com/layervai/qurl-integrations/commit/2f2f397b67611a70306c514ddb78b4dbd44ba135))
* **discord:** cross-replica sub-second view counter via portable interaction-token edit ([#855](https://github.com/layervai/qurl-integrations/issues/855)) ([c600599](https://github.com/layervai/qurl-integrations/commit/c60059923161deadf6c8111146dd958a6dcd0c82))
* **discord:** derive INSTANCE_ID/INSTANCE_IP from os module ([#422](https://github.com/layervai/qurl-integrations/issues/422)) ([f1783e2](https://github.com/layervai/qurl-integrations/commit/f1783e2dde0a750ded1956f1a9a88448b01ec281))
* **discord:** diagnostic warn-log when [@everyone](https://github.com/everyone) button renders disabled ([#451](https://github.com/layervai/qurl-integrations/issues/451)) ([144f218](https://github.com/layervai/qurl-integrations/commit/144f2188f9a67f438e0307f08372476dba42ef04))
* **discord:** edit DM tense on qurl.expired webhook ([#614](https://github.com/layervai/qurl-integrations/issues/614)) ([dfb5649](https://github.com/layervai/qurl-integrations/commit/dfb564908dbb252586988453c24293ce4d27dea0))
* **discord:** edit recipient DMs on successful revoke ([#364](https://github.com/layervai/qurl-integrations/issues/364)) ([da768f7](https://github.com/layervai/qurl-integrations/commit/da768f7079745ea12796e5624244d5c951cbcb66))
* **discord:** exponential-decay backoff at in-flight cap + silent steady-state ([#407](https://github.com/layervai/qurl-integrations/issues/407)) ([5800ee8](https://github.com/layervai/qurl-integrations/commit/5800ee8429355671bf4b8203aec5742ddda12026))
* **discord:** fail-fast on permanent AWS misconfig in event consumer ([#405](https://github.com/layervai/qurl-integrations/issues/405)) ([943406a](https://github.com/layervai/qurl-integrations/commit/943406aae0308f1a92cf6097dbf7803a22ff09e7))
* **discord:** file-attachment overflow for /qurl send confirmation ([#202](https://github.com/layervai/qurl-integrations/issues/202)) ([d347566](https://github.com/layervai/qurl-integrations/commit/d3475662e644ec7677d88b57054fe9b0c21db739))
* **discord:** gate &lt;@&roleId&gt; mentions on MENTION_EVERYONE / role.mentionable ([#326](https://github.com/layervai/qurl-integrations/issues/326)) ([#343](https://github.com/layervai/qurl-integrations/issues/343)) ([315e8a2](https://github.com/layervai/qurl-integrations/commit/315e8a218402494643911420409284277277f41e))
* **discord:** gateway publisher + worker-tier wiring (PR 10, zero-downtime Pillar 1) ([#398](https://github.com/layervai/qurl-integrations/issues/398)) ([922eb74](https://github.com/layervai/qurl-integrations/commit/922eb7446b29328a83c731984a21d62b2114d812))
* **discord:** hide picker after [@everyone](https://github.com/everyone) or voice fan-out ([#382](https://github.com/layervai/qurl-integrations/issues/382)) ([75f657b](https://github.com/layervai/qurl-integrations/commit/75f657b0ad3d16b46813349085fe04f5ec19b9b7))
* **discord:** live view counter in sender confirmation ([#449](https://github.com/layervai/qurl-integrations/issues/449)) ([da3d751](https://github.com/layervai/qurl-integrations/commit/da3d7518366f588aebdee29eda5c06f850dd36b9))
* **discord:** logger-side redaction of 'hash' keys ([#219](https://github.com/layervai/qurl-integrations/issues/219)) ([b21b041](https://github.com/layervai/qurl-integrations/commit/b21b04165c8b5e737eb0dde18ab7dc8f6d01c84b))
* **discord:** move webhook registration to one-shot Lambda ([#472](https://github.com/layervai/qurl-integrations/issues/472)) ([d949d18](https://github.com/layervai/qurl-integrations/commit/d949d18839cf5db7c79eb737062b2072399fd836))
* **discord:** per-guild qurl-service webhook subscriptions (BYOK view counter fix) ([#485](https://github.com/layervai/qurl-integrations/issues/485)) ([b349997](https://github.com/layervai/qurl-integrations/commit/b349997cda555b41f6c53dade6cebad79fd2f97b))
* **discord:** phase 1 monitoring — gateway heartbeat, interaction metrics, guild lifecycle ([#194](https://github.com/layervai/qurl-integrations/issues/194)) ([b96ec40](https://github.com/layervai/qurl-integrations/commit/b96ec40aef74c3669646b647852a0e268a455f03))
* **discord:** pillar 2 cross-process gateway RESUME via @discordjs/ws ([#410](https://github.com/layervai/qurl-integrations/issues/410)) ([f839787](https://github.com/layervai/qurl-integrations/commit/f839787203f43c4a79498280730a8de81667ac7e))
* **discord:** pillar 3 control channel + leader coordinator ([#414](https://github.com/layervai/qurl-integrations/issues/414)) ([6649e22](https://github.com/layervai/qurl-integrations/commit/6649e223155ab1045fa7bb76ea0a02a2f2a62c22))
* **discord:** pillar 3 hot-standby wiring layer ([#417](https://github.com/layervai/qurl-integrations/issues/417)) ([ad726b1](https://github.com/layervai/qurl-integrations/commit/ad726b1557bc9fea2e437c3b7a893afdc133c97b))
* **discord:** pillar 3 lock + peer-heartbeat primitives (pure modules) ([#412](https://github.com/layervai/qurl-integrations/issues/412)) ([a221949](https://github.com/layervai/qurl-integrations/commit/a221949be68b7410ea90719a08f7837a4efeb481))
* **discord:** qurl.accessed webhook receiver + restore view counter UI ([#465](https://github.com/layervai/qurl-integrations/issues/465)) ([b7cfa19](https://github.com/layervai/qurl-integrations/commit/b7cfa193038bb15843939c85a90fcd5009d27c49))
* **discord:** reach watermark-detect over the qURL reverse-tunnel ([#1101](https://github.com/layervai/qurl-integrations/issues/1101), PR-3) ([#828](https://github.com/layervai/qurl-integrations/issues/828)) ([8663c7b](https://github.com/layervai/qurl-integrations/commit/8663c7bca42d85b8749e17c9c3250c7268109d51))
* **discord:** remove the OpenNHP mode concept from the bot ([#1051](https://github.com/layervai/qurl-integrations/issues/1051)) ([83a9b77](https://github.com/layervai/qurl-integrations/commit/83a9b77015adacb30ac6e3b098d31e87f70b24fc))
* **discord:** replace /qurl setup API-key paste with OAuth-redirect flow ([#177](https://github.com/layervai/qurl-integrations/issues/177)) ([79577d2](https://github.com/layervai/qurl-integrations/commit/79577d23170a6e183ccac5d68aca1d26924481c2))
* **discord:** reserve flow_state audit events for event-shipper Pillar 1 ([#245](https://github.com/layervai/qurl-integrations/issues/245)) ([d59b0d1](https://github.com/layervai/qurl-integrations/commit/d59b0d1bcb299d7bddd028622e0ae9132b7609c4))
* **discord:** resolve /qurl map locations server-side (place_id pin) ([#329](https://github.com/layervai/qurl-integrations/issues/329)) ([5002131](https://github.com/layervai/qurl-integrations/commit/5002131d91845eb96e6cfa9a990dfdf2bf72f5e2))
* **discord:** restore voice-channel-everyone on /qurl file + /qurl map ([#330](https://github.com/layervai/qurl-integrations/issues/330)) ([9fa8963](https://github.com/layervai/qurl-integrations/commit/9fa89631c90b3131af7ef48cea695e006943392a))
* **discord:** self-destruct timer in /qurl send ([#235](https://github.com/layervai/qurl-integrations/issues/235)) ([c39a2fb](https://github.com/layervai/qurl-integrations/commit/c39a2fb690798078a1ef060d52a650ae3a14a65b))
* **discord:** self-destruct timer is a true dropdown, not a modal ([#236](https://github.com/layervai/qurl-integrations/issues/236)) ([482a668](https://github.com/layervai/qurl-integrations/commit/482a6680d59186c3b7cc79f0447fbae32283bf44))
* **discord:** show recipient names on /qurl send revoke confirmation ([#198](https://github.com/layervai/qurl-integrations/issues/198)) ([4064e2f](https://github.com/layervai/qurl-integrations/commit/4064e2feaaf4c1b1b0cc0c4c5182b9873ab8589c))
* **discord:** show self-destruct time in post-send confirm header ([#320](https://github.com/layervai/qurl-integrations/issues/320)) ([5d63388](https://github.com/layervai/qurl-integrations/commit/5d6338823a397754bbecb0d3714ac9d9b03e04a9))
* **discord:** state-machine harness for flow_state DDB table ([#246](https://github.com/layervai/qurl-integrations/issues/246)) ([def60af](https://github.com/layervai/qurl-integrations/commit/def60af00ac56d0a274dd6be42b752570d53a85e))
* **discord:** static check for bare DDB reserved-keyword attribute names ([#470](https://github.com/layervai/qurl-integrations/issues/470)) ([85bf587](https://github.com/layervai/qurl-integrations/commit/85bf58748375530c3e21ee8857faec7b8daffff8))
* **discord:** stop() drains in-flight handlers with deadline cap ([#391](https://github.com/layervai/qurl-integrations/issues/391)) ([#395](https://github.com/layervai/qurl-integrations/issues/395)) ([cb17f77](https://github.com/layervai/qurl-integrations/commit/cb17f771450826ac31c904bb3bc736338bea81cf))
* **discord:** structured audit events + 🔗 Step Through DM button ([#142](https://github.com/layervai/qurl-integrations/issues/142)) ([fafbad9](https://github.com/layervai/qurl-integrations/commit/fafbad9aeae842962af1aa57cb4df794ee167124))
* **discord:** surface sender + server provenance on delivery DM ([#377](https://github.com/layervai/qurl-integrations/issues/377)) ([41cacb3](https://github.com/layervai/qurl-integrations/commit/41cacb3db9cef9bbb90b4818c7d8cfdbb6f72f89))
* **discord:** swap UserSelectMenu for MentionableSelectMenu on confirm card ([#324](https://github.com/layervai/qurl-integrations/issues/324)) ([#328](https://github.com/layervai/qurl-integrations/issues/328)) ([b1ab65e](https://github.com/layervai/qurl-integrations/commit/b1ab65e5bb2cc4089307e9b270010ff60042f67b))
* **discord:** toggle /qurl map slash command via MAP_COMMAND_ENABLED (default off) ([#394](https://github.com/layervai/qurl-integrations/issues/394)) ([eaa0abd](https://github.com/layervai/qurl-integrations/commit/eaa0abd686c5274f61dda22c00d15250c6342edb))
* **discord:** trim /qurl send DM embed copy ([#209](https://github.com/layervai/qurl-integrations/issues/209)) ([243f6bc](https://github.com/layervai/qurl-integrations/commit/243f6bc917c9b2fbbef14e6f4cf576ede8e6fbf9))
* **discord:** voice-everyone is default mode when /qurl is invoked from voice (sender excluded) ([#362](https://github.com/layervai/qurl-integrations/issues/362)) ([9eb5ae7](https://github.com/layervai/qurl-integrations/commit/9eb5ae7c954175ce093bace236dfb6395f2c9862))
* **discord:** voice-everyone success-path audit log ([#404](https://github.com/layervai/qurl-integrations/issues/404)) ([109898a](https://github.com/layervai/qurl-integrations/commit/109898ac093af1fb955f6388040e089c69ab579b))
* **discord:** worker-tier SQS event consumer (PR 11, zero-downtime Pillar 1) ([#379](https://github.com/layervai/qurl-integrations/issues/379)) ([f7279a5](https://github.com/layervai/qurl-integrations/commit/f7279a565696f97c8c0257a99aac34bfd510cf17))


### Bug Fixes

* **discord:** add PKCE to Auth0 OAuth ([#853](https://github.com/layervai/qurl-integrations/issues/853)) ([6523cbb](https://github.com/layervai/qurl-integrations/commit/6523cbba36174606a7ad668075e47fd96f1ceba1))
* **discord:** address PR [#240](https://github.com/layervai/qurl-integrations/issues/240) review — design + spike followups ([#241](https://github.com/layervai/qurl-integrations/issues/241)) ([a75c100](https://github.com/layervai/qurl-integrations/commit/a75c100db7092cd682b18e09df3d02f63431658a))
* **discord:** alias `consumed` reserved keyword in qurl_views UpdateExpression ([#467](https://github.com/layervai/qurl-integrations/issues/467)) ([2a8e874](https://github.com/layervai/qurl-integrations/commit/2a8e87442fcd490313e485bce8c4a84a0c00b424))
* **discord:** align detect tunnel self-mint flow ([#891](https://github.com/layervai/qurl-integrations/issues/891)) ([c82cb55](https://github.com/layervai/qurl-integrations/commit/c82cb5552511b776ae8d69f1267832bdea44d34f)), closes [#890](https://github.com/layervai/qurl-integrations/issues/890)
* **discord:** block add recipients during revoke ([#846](https://github.com/layervai/qurl-integrations/issues/846)) ([fbc3221](https://github.com/layervai/qurl-integrations/commit/fbc32216517f6db4b65c3356779e03dee53ed058))
* **discord:** clear cooldown on cancel so user can immediately retry ([#458](https://github.com/layervai/qurl-integrations/issues/458)) ([a37ffd5](https://github.com/layervai/qurl-integrations/commit/a37ffd57bf38d0d7621af50dfb3ce70e191543a8))
* **discord:** close SSRF bypass via IPv4-in-IPv6 embeddings ([#1043](https://github.com/layervai/qurl-integrations/issues/1043)) ([54f1666](https://github.com/layervai/qurl-integrations/commit/54f1666924f5d8994ee02bc3084383cfd1885f01))
* **discord:** collapse /qurl send voice-target options to a single "Everyone in this voice channel" entry (voice-connected only) ([#174](https://github.com/layervai/qurl-integrations/issues/174)) ([2e1cd05](https://github.com/layervai/qurl-integrations/commit/2e1cd0534e58bc1b2f6ca8ec4e563052b13f3fb6))
* **discord:** correct license to MIT ([#629](https://github.com/layervai/qurl-integrations/issues/629)) ([9f98ef1](https://github.com/layervai/qurl-integrations/commit/9f98ef1bdeb46b85b8d248abc29f8c169d1b5389))
* **discord:** decouple gateway health from event-dispatch activity (revert [#208](https://github.com/layervai/qurl-integrations/issues/208) detection signal) ([#210](https://github.com/layervai/qurl-integrations/issues/210)) ([cb1dbc6](https://github.com/layervai/qurl-integrations/commit/cb1dbc679c78b219dd65d9b4a1c8d4824cde6bdf))
* **discord:** deriveInstanceIp skips link-local 169.254/16 (Pillar 3 push-handoff) ([#443](https://github.com/layervai/qurl-integrations/issues/443)) ([dc392ba](https://github.com/layervai/qurl-integrations/commit/dc392ba9ba0282ab67a7bb00b333a0358da836c0))
* **discord:** enable [@everyone](https://github.com/everyone) button in http-only worker mode ([#453](https://github.com/layervai/qurl-integrations/issues/453)) ([7f630c7](https://github.com/layervai/qurl-integrations/commit/7f630c7a7e7c8cb54a0a9f19a28cb7db90ab4d9c))
* **discord:** enforce state-secret length floor on GitHub OAuth flow via shared signer ([#948](https://github.com/layervai/qurl-integrations/issues/948)) ([d75196d](https://github.com/layervai/qurl-integrations/commit/d75196dfc65abb4d92b885108f3e5759ee230bb7))
* **discord:** flip recipient DM to "closed" when a one-time qURL is consumed ([#835](https://github.com/layervai/qurl-integrations/issues/835)) ([310ac74](https://github.com/layervai/qurl-integrations/commit/310ac74ed25202cd9f0ba6bd5a782010580fda59))
* **discord:** forward selfDestructSeconds as session_duration on mintLinks ([#483](https://github.com/layervai/qurl-integrations/issues/483)) ([86eb2eb](https://github.com/layervai/qurl-integrations/commit/86eb2eb5aee2c3e492103ef7400f3b48de25dbf8))
* **discord:** gateway-ws-shim provides connect()/isConnected() for Pillar 3 ([#437](https://github.com/layervai/qurl-integrations/issues/437)) ([bc0aecb](https://github.com/layervai/qurl-integrations/commit/bc0aecbfba1d5794886141a770a48623b4e52c92))
* **discord:** guard add-recipient writes after revoke ([#906](https://github.com/layervai/qurl-integrations/issues/906)) ([ea9fbaf](https://github.com/layervai/qurl-integrations/commit/ea9fbaf73bce02b49e02f151425d27df352d753c))
* **discord:** host-pin the detect tunnel target to the qURL tunnel domain ([#832](https://github.com/layervai/qurl-integrations/issues/832)) ([#838](https://github.com/layervai/qurl-integrations/issues/838)) ([6ce55ae](https://github.com/layervai/qurl-integrations/commit/6ce55ae947bbc3e31cc683ada22b532d7d3273c2))
* **discord:** http-tier interaction.guild resolution + worker-tier regression tests ([#445](https://github.com/layervai/qurl-integrations/issues/445)) ([f147a2a](https://github.com/layervai/qurl-integrations/commit/f147a2afc48fccd49c91dcd277673b8332502863))
* **discord:** import REVOKE_CONTENT_SAFE_MAX in commands.js ([#204](https://github.com/layervai/qurl-integrations/issues/204)) ([967a3ec](https://github.com/layervai/qurl-integrations/commit/967a3ec1ef5eb4547fe8dea9bb86df74de73237c))
* **discord:** kind-first key mint and env-extendable detect hosts ([#1018](https://github.com/layervai/qurl-integrations/issues/1018)) ([b579348](https://github.com/layervai/qurl-integrations/commit/b579348fdaea9b6c7ce04ea749c0158e509a740c))
* **discord:** log md5_prefix instead of full MD5 on upload ([#218](https://github.com/layervai/qurl-integrations/issues/218)) ([d48c627](https://github.com/layervai/qurl-integrations/commit/d48c6274070578f39c769854d97a2437bc3fa912))
* **discord:** make /qurl send file prompt mobile-friendly ([#237](https://github.com/layervai/qurl-integrations/issues/237)) ([740a039](https://github.com/layervai/qurl-integrations/commit/740a039bd4aafb87b33e2d485dc85f4ab38e1e11))
* **discord:** name the host that tripped the SSRF guards ([#1072](https://github.com/layervai/qurl-integrations/issues/1072)) ([2814681](https://github.com/layervai/qurl-integrations/commit/28146811514589162e996a1c7cbde8efb008f9e6))
* **discord:** paginate guild members via REST for [@everyone](https://github.com/everyone) in http-only worker mode ([#456](https://github.com/layervai/qurl-integrations/issues/456)) ([a1fa1fa](https://github.com/layervai/qurl-integrations/commit/a1fa1faeaf2f726cbccff53ce159bdd4af536c05))
* **discord:** parse qurl webhook owner from raw body ([#745](https://github.com/layervai/qurl-integrations/issues/745)) ([626a687](https://github.com/layervai/qurl-integrations/commit/626a687a79cba4e9aa5ec062972b5ad13146c863)), closes [#492](https://github.com/layervai/qurl-integrations/issues/492)
* **discord:** polish /qurl send dropdown and add DM late-drop hint ([#173](https://github.com/layervai/qurl-integrations/issues/173)) ([1819609](https://github.com/layervai/qurl-integrations/commit/1819609960e3450ca37f6e85f4107145f5a5c5a8))
* **discord:** pre-check text-resolved recipients in confirm-card picker ([#349](https://github.com/layervai/qurl-integrations/issues/349)) ([a5d3576](https://github.com/layervai/qurl-integrations/commit/a5d3576041e9b0cdf29fe98185c9b96685398344))
* **discord:** pre-warm guild.members cache before [@everyone](https://github.com/everyone) / role expansion ([#363](https://github.com/layervai/qurl-integrations/issues/363)) ([c00811e](https://github.com/layervai/qurl-integrations/commit/c00811e7b396baf28f55b436ce91220a8c5d3d53))
* **discord:** refuse to persist orphan OAuth tokens when KEK is absent ([#189](https://github.com/layervai/qurl-integrations/issues/189)) ([4bb0ffe](https://github.com/layervai/qurl-integrations/commit/4bb0ffeaeac4b347593b64c42713c49483a2e667))
* **discord:** repair Step-3 user-select test mocks after [#212](https://github.com/layervai/qurl-integrations/issues/212) ([#238](https://github.com/layervai/qurl-integrations/issues/238)) ([93fb423](https://github.com/layervai/qurl-integrations/commit/93fb423aca3155811646267772c530647e9482e6))
* **discord:** repoint ddb-store healthCheck at guild_configs ([#170](https://github.com/layervai/qurl-integrations/issues/170)) ([c7a22d5](https://github.com/layervai/qurl-integrations/commit/c7a22d558dcd4813973298d3e318864d77d98bbe))
* **discord:** require https BASE_URL at boot when qURL OAuth setup is configured ([#842](https://github.com/layervai/qurl-integrations/issues/842)) ([e4042dc](https://github.com/layervai/qurl-integrations/commit/e4042dc0dfbff901e6ca07ea89b8654fd61c294f))
* **discord:** restore button-driven selection on /qurl file + /qurl map confirm card ([#308](https://github.com/layervai/qurl-integrations/issues/308)) ([acf9066](https://github.com/layervai/qurl-integrations/commit/acf90665d4b6eaa17eb144979862114095eb4a91))
* **discord:** restore channel notification on [@everyone](https://github.com/everyone) / voice mode sends ([#446](https://github.com/layervai/qurl-integrations/issues/446)) ([144c38d](https://github.com/layervai/qurl-integrations/commit/144c38d0a06eab1fb72602e26fabcf4f658f1917))
* **discord:** restore multi-user select on /qurl send "A specific user" target ([#212](https://github.com/layervai/qurl-integrations/issues/212)) ([5b2f0e6](https://github.com/layervai/qurl-integrations/commit/5b2f0e62469e73bf00599aba9e5176186ff909b1))
* **discord:** seed client.user via REST in http-only mode (interaction reconstruction) ([#444](https://github.com/layervai/qurl-integrations/issues/444)) ([7128120](https://github.com/layervai/qurl-integrations/commit/7128120cee03c13683ca931f4057324babcd9ea0))
* **discord:** send qURL label on create (was description) ([#635](https://github.com/layervai/qurl-integrations/issues/635)) ([29a2cde](https://github.com/layervai/qurl-integrations/commit/29a2cde9c66fa551b6d5e105aaee867420546242))
* **discord:** smoke-test import path drags in discord.js — extract pure-string render module ([#201](https://github.com/layervai/qurl-integrations/issues/201)) ([790bde1](https://github.com/layervai/qurl-integrations/commit/790bde1a66d1ccbd800359d33059c6ca799e6bd6))
* **discord:** stop stacking ephemerals on dead-flow component clicks ([#374](https://github.com/layervai/qurl-integrations/issues/374)) ([d167c11](https://github.com/layervai/qurl-integrations/commit/d167c11d0a12bcfd7de2324fc0e243ca33036763))
* **discord:** suppress misleading `0 of N viewed` counter until webhook lands ([#455](https://github.com/layervai/qurl-integrations/issues/455)) ([85ae8e5](https://github.com/layervai/qurl-integrations/commit/85ae8e5b710c6ee1a0646e9a365c53919f175cf2))
* **discord:** surface partial mint links for reconciliation ([#900](https://github.com/layervai/qurl-integrations/issues/900)) ([cec6c18](https://github.com/layervai/qurl-integrations/commit/cec6c184292ee3751e722a90e1497340d499e867))
* **discord:** trim /qurl setup blurb + surface api_key_limit specifically ([#197](https://github.com/layervai/qurl-integrations/issues/197)) ([47a9fbc](https://github.com/layervai/qurl-integrations/commit/47a9fbc62d209d9de441849d799570ff4cdda5a0))
* **discord:** url-migration cleanup in webhook-registrar (prevent orphan subs on base_url rename) ([#826](https://github.com/layervai/qurl-integrations/issues/826)) ([c4b9a07](https://github.com/layervai/qurl-integrations/commit/c4b9a0738c1cdc275665324352270c12e8196184))
* **discord:** use closed copy for expired qURLs ([#836](https://github.com/layervai/qurl-integrations/issues/836)) ([2794872](https://github.com/layervai/qurl-integrations/commit/27948728e2dcda260404cbc2172d5215fb2e62c6))
* **discord:** use nonce CSP for OAuth pages ([#852](https://github.com/layervai/qurl-integrations/issues/852)) ([09348fa](https://github.com/layervai/qurl-integrations/commit/09348fab89e57125a459ec16dc95abb26f1c072b))
* **shared:** redact hash-family keys in Slack logs ([#753](https://github.com/layervai/qurl-integrations/issues/753)) ([cc1c99e](https://github.com/layervai/qurl-integrations/commit/cc1c99e0f7737b72ac9732fc963dfacf92fb63e1)), closes [#225](https://github.com/layervai/qurl-integrations/issues/225)
* **slack:** send connector bootstrap key_type ([#910](https://github.com/layervai/qurl-integrations/issues/910)) ([2e84809](https://github.com/layervai/qurl-integrations/commit/2e8480958f1517dbc9194fe069516c8c4b4f3af0))
