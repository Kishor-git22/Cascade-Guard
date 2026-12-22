# Changelog

## [1.8.2](https://github.com/Kishor-git22/Cascade-Guard/compare/v1.8.1...v1.8.2) (2026-12-22)


### Bug Fixes

* drop Banking77 train texts that also appear in test ([2c3b0e5](https://github.com/Kishor-git22/Cascade-Guard/commit/2c3b0e516ab8a516c617bce385e6c91b2eb34ff7))


### Maintenance

* **deps:** bump the actions-minor-patch group with 2 updates ([a4d1313](https://github.com/Kishor-git22/Cascade-Guard/commit/a4d1313f5a2b9473f42b8382d7b7796995cd8ee3))
* **deps:** bump the gomod-minor-patch group in /go with 3 updates ([9c2ce7d](https://github.com/Kishor-git22/Cascade-Guard/commit/9c2ce7d171203da16b1a181a100eb92a1190cd65))

## [1.8.1](https://github.com/Kishor-git22/Cascade-Guard/compare/v1.8.0...v1.8.1) (2026-12-21)


### Bug Fixes

* report LLM cache hits from the gateway, not from a zero cost ([8fe3d4a](https://github.com/Kishor-git22/Cascade-Guard/commit/8fe3d4a2ea4c1ae1bbdf05dc1304011486730db1))


### Maintenance

* add the LLM-only baseline results on the Banking77 test split ([95de046](https://github.com/Kishor-git22/Cascade-Guard/commit/95de046b94a472585855c59b2862579f66d55daf))
* run the LLM-only baseline and commit the results table ([d3e6f43](https://github.com/Kishor-git22/Cascade-Guard/commit/d3e6f43a0ea7c9a5e0a1bf1101ae30228cce7505))

## [1.8.0](https://github.com/Kishor-git22/Cascade-Guard/compare/v1.7.0...v1.8.0) (2026-12-21)


### Features

* add a bring-your-own OpenAI-compatible LLM provider ([4629d11](https://github.com/Kishor-git22/Cascade-Guard/commit/4629d1108c22e550c9aaaa85606a480157fce323))
* add a bring-your-own OpenAI-compatible LLM provider ([91547f8](https://github.com/Kishor-git22/Cascade-Guard/commit/91547f8ee71aacbd8af77338e657d42997de730c))


### Bug Fixes

* refuse priced LLM replies without token usage so the daily cap counts them ([5d8cbf5](https://github.com/Kishor-git22/Cascade-Guard/commit/5d8cbf5cfaffa0e27ddb18536ed603f882779744))

## [1.7.0](https://github.com/Kishor-git22/Cascade-Guard/compare/v1.6.0...v1.7.0) (2026-12-21)


### Features

* add the eval CLI with bootstrap metrics and a cost guard ([0fb09f6](https://github.com/Kishor-git22/Cascade-Guard/commit/0fb09f68a6962d90c0d2349f72f2a6252ae42b4e))
* add the eval CLI with bootstrap metrics and a cost guard ([260241d](https://github.com/Kishor-git22/Cascade-Guard/commit/260241deab6b711d113d9fbe9766e47d53826c3f))


### Bug Fixes

* write the eval report even when the audit check cannot reach the core ([64dfd9f](https://github.com/Kishor-git22/Cascade-Guard/commit/64dfd9f65ec05054eafcbee75b9482f476222df8))

## [1.6.0](https://github.com/Kishor-git22/Cascade-Guard/compare/v1.5.0...v1.6.0) (2026-12-21)


### Features

* add the gateway classify API with a rate limit and daily USD cap ([f8b8a29](https://github.com/Kishor-git22/Cascade-Guard/commit/f8b8a2946928007dddc7058e9798bb15fa78abf3))
* add the gateway classify API with a rate limit and daily USD cap ([14f0fc1](https://github.com/Kishor-git22/Cascade-Guard/commit/14f0fc16250ef833c10eef3cfa70aa9734b81a53))

## [1.5.0](https://github.com/Kishor-git22/Cascade-Guard/compare/v1.4.0...v1.5.0) (2026-12-20)


### Features

* add the Go LLM client with a disk cache and cost ([82db048](https://github.com/Kishor-git22/Cascade-Guard/commit/82db0489e1b8c3a94bd8261acdbbf5896510ce52))

## [1.4.0](https://github.com/Kishor-git22/Cascade-Guard/compare/v1.3.0...v1.4.0) (2026-12-20)


### Features

* add the core gRPC server with Classify stub, Finalize guard and audit ([e2b1800](https://github.com/Kishor-git22/Cascade-Guard/commit/e2b1800882adca3a7154d7e149a4100cd8dd951a))
* add the core gRPC server with Classify stub, Finalize guard and audit ([5bdecb2](https://github.com/Kishor-git22/Cascade-Guard/commit/5bdecb297f4ca1a8328b6c28301d22e70a6e7ce7))


### Bug Fixes

* hold a ticket while its audit write runs and use the hmac crate ([642f6d0](https://github.com/Kishor-git22/Cascade-Guard/commit/642f6d06bb0bf2961c2fc3d88d92a37103001403))

## [1.3.0](https://github.com/Kishor-git22/Cascade-Guard/compare/v1.2.1...v1.3.0) (2026-12-20)


### Features

* add the hash-chained audit log with verify_chain ([ca3ca8e](https://github.com/Kishor-git22/Cascade-Guard/commit/ca3ca8e35211e9df9eed3aaa4c8705fa4c42a52f))
* add the hash-chained audit log with verify_chain ([a9c14fe](https://github.com/Kishor-git22/Cascade-Guard/commit/a9c14fecf7986a6c202e9ee0a0aa5c2cf1305e5c))

## [1.2.1](https://github.com/Kishor-git22/Cascade-Guard/compare/v1.2.0...v1.2.1) (2026-12-19)


### Bug Fixes

* widen redaction to OTPs, CVVs, Indic digits and more phone and card formats ([87611bd](https://github.com/Kishor-git22/Cascade-Guard/commit/87611bde881e6be1eebc20a3e4ce8a86a24127a7))
* widen redaction to OTPs, CVVs, Indic digits and more phone and card formats ([2fac99b](https://github.com/Kishor-git22/Cascade-Guard/commit/2fac99b43ab0d858be5e487ab40c01b034c8b225))

## [1.2.0](https://github.com/Kishor-git22/Cascade-Guard/compare/v1.1.1...v1.2.0) (2026-12-19)


### Features

* offline fallback-rate spike for the router ([a11a25f](https://github.com/Kishor-git22/Cascade-Guard/commit/a11a25fde875cc38c6a29c7ee51ecd3f8eb676ac))
* offline fallback-rate spike for the router ([aa17f96](https://github.com/Kishor-git22/Cascade-Guard/commit/aa17f961ee7b4e9336567a907c8c0d9865dd8b10))


### Bug Fixes

* exclude the spike script from coverage and avoid float equality ([8b2b3c4](https://github.com/Kishor-git22/Cascade-Guard/commit/8b2b3c48325d618b2b466a8ea8fcaa9ac7a1a4ae))
* state the critical-recall gap and test the spike decision ([9f783ab](https://github.com/Kishor-git22/Cascade-Guard/commit/9f783ab1ca2bc0b46fa6594d4264c2cda13f2adf))

## [1.1.1](https://github.com/Kishor-git22/Cascade-Guard/compare/v1.1.0...v1.1.1) (2026-12-19)


### Bug Fixes

* refuse a zero small-model cost in savings and break-even ([9212c93](https://github.com/Kishor-git22/Cascade-Guard/commit/9212c93d077eeae34c3869b994043fff071a95a7))


### Documentation

* cost model, break-even and stop rule ([1ead483](https://github.com/Kishor-git22/Cascade-Guard/commit/1ead4834e9e1bc3833372228722177b695bb2ccb))

## [1.1.0](https://github.com/Kishor-git22/Cascade-Guard/compare/v1.0.0...v1.1.0) (2026-12-19)


### Features

* proto contract and Rust/Go codegen ([d3b4e08](https://github.com/Kishor-git22/Cascade-Guard/commit/d3b4e0821fab4bed6eb1da036a7acdf9712f2195))
* proto contract and Rust/Go codegen ([0acb600](https://github.com/Kishor-git22/Cascade-Guard/commit/0acb60062c2489f117cdceed357d60a2218c44a2))


### Bug Fixes

* bump golang.org/x/net to v0.64.0 and Go to 1.27.5 for GO-2026-7051/7052 ([e78d53d](https://github.com/Kishor-git22/Cascade-Guard/commit/e78d53db8c4435dcc19e2b0086d0e15e9cea053d))
* escape # in the buf breaking target ([9aafb14](https://github.com/Kishor-git22/Cascade-Guard/commit/9aafb147cbb8716ee14241375883c4e94a6f07bf))

## 1.0.0 (2026-12-19)


### Features

* add Banking77 data prep with frozen splits and manifest ([0c934b0](https://github.com/Kishor-git22/Cascade-Guard/commit/0c934b0b99d74f1b164ea24261f182204e5a7c5e))
* add Banking77 data prep with frozen splits and manifest ([27da2ad](https://github.com/Kishor-git22/Cascade-Guard/commit/27da2ad279a5ffd22f2e31b121b171c4a31e8223))
* add policy crate with critical rule and reply checker ([a16e563](https://github.com/Kishor-git22/Cascade-Guard/commit/a16e563a71df301391cca231214a2ccf8851883e))
* add policy crate with critical rule and reply checker ([f9de0c7](https://github.com/Kishor-git22/Cascade-Guard/commit/f9de0c71edf5cd526207b59313579b9a740e0833))
* add policy.yaml mapping all 77 Banking77 intents ([84c6770](https://github.com/Kishor-git22/Cascade-Guard/commit/84c6770e7b33a8de3642cc001d438883afaedc37))
* add policy.yaml mapping all 77 Banking77 intents ([2fa2479](https://github.com/Kishor-git22/Cascade-Guard/commit/2fa2479de6a502aea19bbb6102265b014b97f3fb))
* add redact crate for PAN, Aadhaar, card, UPI and phone ([2b1ce2c](https://github.com/Kishor-git22/Cascade-Guard/commit/2b1ce2c4c0748a9621dcbe2a6da0536829a9dd59))
* add redact crate for PAN, Aadhaar, card, UPI and phone ([a42ff64](https://github.com/Kishor-git22/Cascade-Guard/commit/a42ff649ad4615bb4840d64263aff4acc07e234c))


### Bug Fixes

* refuse audit paths outside the working directory ([4be7260](https://github.com/Kishor-git22/Cascade-Guard/commit/4be726068baced40c306f0caca23493e96f4ac19))


### Documentation

* add architecture decision records 0001-0006 ([d69a062](https://github.com/Kishor-git22/Cascade-Guard/commit/d69a062bbd70a80e358340ddd2bc65d04b997451))
* add architecture decision records 0001-0006 ([ca1a5a6](https://github.com/Kishor-git22/Cascade-Guard/commit/ca1a5a667fa150d4bb499b1e54192f9e0ea7ce96))
* add project spec and Claude project instructions ([#39](https://github.com/Kishor-git22/Cascade-Guard/issues/39)) ([99d8e96](https://github.com/Kishor-git22/Cascade-Guard/commit/99d8e964166598992bce01c19315a40d8d5ed8b6))
* add security policy ([87181be](https://github.com/Kishor-git22/Cascade-Guard/commit/87181bef88b550abec79b03630fee8cdf0598d62))
* add security policy ([e2f9510](https://github.com/Kishor-git22/Cascade-Guard/commit/e2f95102e5c520908bd46bbdf3ea7eae4491451e))
* add STRIDE threat model with tests and issues per threat ([107d225](https://github.com/Kishor-git22/Cascade-Guard/commit/107d225cd38f8411ca754ed0d4a358f9048e7262))
* add STRIDE threat model with tests and issues per threat ([053c3b8](https://github.com/Kishor-git22/Cascade-Guard/commit/053c3b82c1dd1b01507f8dc00527f3e3d473c1a0))
* link audit anchoring and reply-checker follow-ups in threat model ([7569afc](https://github.com/Kishor-git22/Cascade-Guard/commit/7569afc0d2d9ef4bcb68481ccda71bd168d262fb))
* move spec to docs/design.md and add CONTRIBUTING.md ([5cd4e4c](https://github.com/Kishor-git22/Cascade-Guard/commit/5cd4e4c85a384abe285f60ce035144e57cbae83e))
* move spec to docs/design.md and add CONTRIBUTING.md ([d4f6d90](https://github.com/Kishor-git22/Cascade-Guard/commit/d4f6d90f313ce8d81dd30bde3ddc72bd5346d262))


### Maintenance

* add cargo-deny, govulncheck and coverage reports ([88bf2c8](https://github.com/Kishor-git22/Cascade-Guard/commit/88bf2c8df3cd7258af271c8c4ff60cb1e284ec0e))
* add cargo-deny, govulncheck and coverage reports ([5bbdd4c](https://github.com/Kishor-git22/Cascade-Guard/commit/5bbdd4c0cb5000c95a663d22d0c83820b7434292))
* add Dependabot for actions, cargo, gomod and uv ([8c56774](https://github.com/Kishor-git22/Cascade-Guard/commit/8c56774e34030eb8bbf22dcb82dac1e39865930f))
* add Dependabot for actions, cargo, gomod and uv ([b16ac7f](https://github.com/Kishor-git22/Cascade-Guard/commit/b16ac7f468b5312c12ecb9bb680dab6e48da4e4d))
* add GitHub Actions pipeline for Rust, Go, Python, secrets and SAST ([#55](https://github.com/Kishor-git22/Cascade-Guard/issues/55)) ([edf92bf](https://github.com/Kishor-git22/Cascade-Guard/commit/edf92bfea529a6b5a10c8d51d4125ce6c1dd45b1))
* add Go module skeleton with gateway and eval commands ([#53](https://github.com/Kishor-git22/Cascade-Guard/issues/53)) ([4dd77ad](https://github.com/Kishor-git22/Cascade-Guard/commit/4dd77ad4d3460e8107faf2600f8ea4fac8d9d65f))
* add license, community files, templates and PR title check ([b244da6](https://github.com/Kishor-git22/Cascade-Guard/commit/b244da6668f4fe95e59cdc8b801815a4ccd4ba37))
* add license, community files, templates and PR title check ([2e0faef](https://github.com/Kishor-git22/Cascade-Guard/commit/2e0faefd78ec07cc9ca6922f574c71e325af18c5))
* add Makefile, config.yaml and .env.example; CI runs make targets ([8bc4bec](https://github.com/Kishor-git22/Cascade-Guard/commit/8bc4bec4d06b3c1f7e823ce25fff07866bee026e))
* add Makefile, config.yaml and .env.example; CI runs make targets ([4355366](https://github.com/Kishor-git22/Cascade-Guard/commit/43553665bea4aac54af446f95ec913ce4184116f))
* add proto module with buf lint and format checks ([e27a401](https://github.com/Kishor-git22/Cascade-Guard/commit/e27a40167fc0d19d88684c844fbc77350a0f096d))
* add proto module with buf lint and format checks ([f1649f4](https://github.com/Kishor-git22/Cascade-Guard/commit/f1649f4c1f9150fc6b9eb81fdeb838d3a48e80d3))
* add Rust workspace with six placeholder crates ([#52](https://github.com/Kishor-git22/Cascade-Guard/issues/52)) ([6525b4f](https://github.com/Kishor-git22/Cascade-Guard/commit/6525b4fd2fcc8626361312e09854889b2957cc05))
* add training uv project with ruff, pytest and pip-audit ([#54](https://github.com/Kishor-git22/Cascade-Guard/issues/54)) ([a224408](https://github.com/Kishor-git22/Cascade-Guard/commit/a2244086aadc7e5310fb077648e86c06d11831cb))
* open release PRs with the cascade-guard-bot app token ([1c3a8e3](https://github.com/Kishor-git22/Cascade-Guard/commit/1c3a8e31cd4c92c0beeedb1357343c8fb1fcba4f))
* open release PRs with the cascade-guard-bot app token ([5c6b2d5](https://github.com/Kishor-git22/Cascade-Guard/commit/5c6b2d5da5be86b4d6f0993033ee99af6563a798))
* pin a dated nightly for the fuzz job ([77a7448](https://github.com/Kishor-git22/Cascade-Guard/commit/77a744872589a6cbc38f8c3d56eb8b01c2fa269a))
* report CI script coverage to SonarCloud ([596b4b9](https://github.com/Kishor-git22/Cascade-Guard/commit/596b4b9666edfdedc9d3f50e06df88020defb405))
* staged pipeline with CI status, SonarCloud, Claude product review and release-please ([74f9ddf](https://github.com/Kishor-git22/Cascade-Guard/commit/74f9ddfb9e20b474727a18e83d6d8f725c535974))
* staged pipeline with CI status, SonarCloud, Claude product review and release-please ([dde4bbd](https://github.com/Kishor-git22/Cascade-Guard/commit/dde4bbd9e37c4450af756173b415451b822f8846))
* widen Claude review to security, correctness, tests and improvements ([dccb1db](https://github.com/Kishor-git22/Cascade-Guard/commit/dccb1dbb165c53421193c7ec1e9900bcb521e4d8))
* widen Claude review to security, correctness, tests and improvements ([3c30dfa](https://github.com/Kishor-git22/Cascade-Guard/commit/3c30dfa1b79d8dbceb8b778ac463199a630924d2))
