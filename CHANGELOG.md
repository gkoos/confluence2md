# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project follows [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [1.8.2](https://github.com/gkoos/confluence2md/compare/v1.8.1...v1.8.2) (2026-12-28)


### Bug Fixes

* **deps:** use the shared connectors from the eris module ([#143](https://github.com/gkoos/confluence2md/issues/143)) ([6706fc2](https://github.com/gkoos/confluence2md/commit/6706fc237da74d4f51f6b54e045d50b1268400f2))

## [1.8.1](https://github.com/gkoos/confluence2md/compare/v1.8.0...v1.8.1) (2026-12-27)


### Bug Fixes

* convert pages with the shared ADF renderer ([6395cd7](https://github.com/gkoos/confluence2md/commit/6395cd7b2fee28bbe7dadcf8aee71d75652575ea))

## [1.8.0](https://github.com/gkoos/confluence2md/compare/v1.7.1...v1.8.0) (2026-12-26)


### Features

* refresh dynamic comment and macro changes on updates ([a07a121](https://github.com/gkoos/confluence2md/commit/a07a121cec557a80558802268b19689fbcf3c4f6))

## [1.7.1](https://github.com/gkoos/confluence2md/compare/v1.7.0...v1.7.1) (2026-12-18)


### Bug Fixes

* **crawl:** enqueue seed pages without holding the session lock ([#130](https://github.com/gkoos/confluence2md/issues/130)) ([2a953f1](https://github.com/gkoos/confluence2md/commit/2a953f145827ee1b84dc0d74408dc7f84dee487c))
* **crawl:** follow child pages through folders and other containers ([#132](https://github.com/gkoos/confluence2md/issues/132)) ([4b2cc2b](https://github.com/gkoos/confluence2md/commit/4b2cc2b9cc7a3b0478f4c90544fda3751fb49fad)), closes [#131](https://github.com/gkoos/confluence2md/issues/131)

## [1.7.0](https://github.com/gkoos/confluence2md/compare/v1.6.2...v1.7.0) (2026-11-27)


### Features

* add --log-format json for machine-readable progress ([#123](https://github.com/gkoos/confluence2md/issues/123)) ([6031d22](https://github.com/gkoos/confluence2md/commit/6031d22643cf23a6e3d287822ca937575a77835e))
* make the crawl time limit configurable ([#121](https://github.com/gkoos/confluence2md/issues/121)) ([6ed3cf2](https://github.com/gkoos/confluence2md/commit/6ed3cf23a5106bdac1e6be0cf015d293f1a7d4c6))
* report failure types through distinct exit codes ([#120](https://github.com/gkoos/confluence2md/issues/120)) ([659fa34](https://github.com/gkoos/confluence2md/commit/659fa346dc89f3a98b55eee1291d09145142dee5))
* stop the crawl cleanly on SIGINT and SIGTERM ([#122](https://github.com/gkoos/confluence2md/issues/122)) ([e5cf781](https://github.com/gkoos/confluence2md/commit/e5cf781f76472560b42ce14396204a701db149a4))

## [1.6.2](https://github.com/gkoos/confluence2md/compare/v1.6.1...v1.6.2) (2026-10-20)


### Bug Fixes

* rewrite links with bracketed labels and self-anchor links ([#116](https://github.com/gkoos/confluence2md/issues/116)) ([57fe316](https://github.com/gkoos/confluence2md/commit/57fe3167c8ac82d4be07ddc4987da7a595a7f250))

## [1.6.1](https://github.com/gkoos/confluence2md/compare/v1.6.0...v1.6.1) (2026-09-20)


### Bug Fixes

* honor the run context when enriching link labels ([#109](https://github.com/gkoos/confluence2md/issues/109)) ([2d08868](https://github.com/gkoos/confluence2md/commit/2d0886879285405136b5ae98f6e23c6d3a1f57b8))
* retry only transient transport errors ([#111](https://github.com/gkoos/confluence2md/issues/111)) ([af8d29b](https://github.com/gkoos/confluence2md/commit/af8d29b0fc051fe2b56ee65b9ee97017a707f66a))

## [1.6.0](https://github.com/gkoos/confluence2md/compare/v1.5.0...v1.6.0) (2026-09-20)


### Features

* qualify page keys and output filenames with the host ([#105](https://github.com/gkoos/confluence2md/issues/105)) ([0b99987](https://github.com/gkoos/confluence2md/commit/0b99987f8f5f6b60ff10cc083f61e4612a6bfcc8))


### Bug Fixes

* preserve blank-line runs inside fenced code blocks ([#108](https://github.com/gkoos/confluence2md/issues/108)) ([5e7ec64](https://github.com/gkoos/confluence2md/commit/5e7ec64b83700763f5342d72bb8621066687844b))
* scope display-name cache per client and stop caching failures ([#107](https://github.com/gkoos/confluence2md/issues/107)) ([a2438ae](https://github.com/gkoos/confluence2md/commit/a2438ae47d58f909ba75e45305c86e6172fd0ddf))

## [1.5.0](https://github.com/gkoos/confluence2md/compare/v1.4.0...v1.5.0) (2026-09-19)


### Features

* support crawling multiple Confluence hosts ([#103](https://github.com/gkoos/confluence2md/issues/103)) ([7775758](https://github.com/gkoos/confluence2md/commit/7775758cb30d294c62ea3ef75e408976033d3233))

## [1.4.0](https://github.com/gkoos/confluence2md/compare/v1.3.5...v1.4.0) (2026-09-19)


### Features

* add --version flag and startup version log ([#100](https://github.com/gkoos/confluence2md/issues/100)) ([e076322](https://github.com/gkoos/confluence2md/commit/e076322466a4382435b4aaf2273b0c2c2f92af49)), closes [#96](https://github.com/gkoos/confluence2md/issues/96)
* support Atlassian API tokens with scopes ([#98](https://github.com/gkoos/confluence2md/issues/98)) ([26cc788](https://github.com/gkoos/confluence2md/commit/26cc788e49fd36b68b3f40ff01c521f9a4eea67b))

## [1.3.5](https://github.com/gkoos/confluence2md/compare/v1.3.4...v1.3.5) (2026-08-17)


### Bug Fixes

* stream attachment downloads to disk instead of buffering in memory ([#92](https://github.com/gkoos/confluence2md/issues/92)) ([5e6f7bf](https://github.com/gkoos/confluence2md/commit/5e6f7bf575675c1cfd26816acfd1664f0e0c0ab3)), closes [#79](https://github.com/gkoos/confluence2md/issues/79)
* validate seeds before clearing output directory ([#89](https://github.com/gkoos/confluence2md/issues/89)) ([dc94eaa](https://github.com/gkoos/confluence2md/commit/dc94eaafe92b9b4fbe33c3c3ddb6fcf6f7ea4a3d)), closes [#72](https://github.com/gkoos/confluence2md/issues/72)
* write metadata.json atomically via temp file and rename ([#91](https://github.com/gkoos/confluence2md/issues/91)) ([df58626](https://github.com/gkoos/confluence2md/commit/df586266beea1ee62e9f8d56735214e874d7afbb)), closes [#76](https://github.com/gkoos/confluence2md/issues/76)

## [1.3.4](https://github.com/gkoos/confluence2md/compare/v1.3.3...v1.3.4) (2026-08-17)


### Bug Fixes

* **attachments:** enforce configured size limits and detect truncation ([#83](https://github.com/gkoos/confluence2md/issues/83)) ([3af6d80](https://github.com/gkoos/confluence2md/commit/3af6d80170bfc7a14e8335d170a33cf3265e2fb5)), closes [#71](https://github.com/gkoos/confluence2md/issues/71)
* **attachments:** sanitize filenames to prevent path traversal ([#84](https://github.com/gkoos/confluence2md/issues/84)) ([31f80e1](https://github.com/gkoos/confluence2md/commit/31f80e14aa2ca3140e9ea37938e6c72a7291794b)), closes [#70](https://github.com/gkoos/confluence2md/issues/70)
* **config:** support CONFLUENCE_TOKEN and CONFLUENCE_USERNAME env vars ([#86](https://github.com/gkoos/confluence2md/issues/86)) ([dc43717](https://github.com/gkoos/confluence2md/commit/dc43717c76c288417ad6cc31ae93f19cddf1f77f)), closes [#74](https://github.com/gkoos/confluence2md/issues/74)
* **confluence:** avoid credential leak on cross-host comment pagination ([#85](https://github.com/gkoos/confluence2md/issues/85)) ([4838770](https://github.com/gkoos/confluence2md/commit/4838770fab6218ac4dbe1db386ab7402999c42ad)), closes [#73](https://github.com/gkoos/confluence2md/issues/73)
* **crawler:** return cancellation error and fix totalFetched data race ([#81](https://github.com/gkoos/confluence2md/issues/81)) ([b504ab1](https://github.com/gkoos/confluence2md/commit/b504ab1d1ee94908fd5b66cd9676bf886fa54d47))

## [1.3.3](https://github.com/gkoos/confluence2md/compare/v1.3.2...v1.3.3) (2026-08-04)


### Bug Fixes

* **crawler:** skip trashed pages in full mode ([#67](https://github.com/gkoos/confluence2md/issues/67)) ([9c839cd](https://github.com/gkoos/confluence2md/commit/9c839cd069c5872cc3616b10ee919632472f8d29))

## [1.3.2](https://github.com/gkoos/confluence2md/compare/v1.3.1...v1.3.2) (2026-08-04)


### Code Refactoring

* **convert:** unify HTML cell renderer dispatch ([#65](https://github.com/gkoos/confluence2md/issues/65)) ([e738afe](https://github.com/gkoos/confluence2md/commit/e738afee568b1029f61be0d812e8a62faca77c92))

## [1.3.1](https://github.com/gkoos/confluence2md/compare/v1.3.0...v1.3.1) (2026-08-03)


### Bug Fixes

* **crawler:** handle deleted pages in updates mode ([#62](https://github.com/gkoos/confluence2md/issues/62)) ([d7c42e4](https://github.com/gkoos/confluence2md/commit/d7c42e463adcadd1a18250fb61be02f2960b1535))

## [1.3.0](https://github.com/gkoos/confluence2md/compare/v1.2.0...v1.3.0) (2026-07-08)


### Features

* add optional fire-and-forget post-crawl hook ([#56](https://github.com/gkoos/confluence2md/issues/56)) ([4653865](https://github.com/gkoos/confluence2md/commit/4653865bd24d86c39e34e792eaa1faea5ed96316))

## [1.2.0](https://github.com/gkoos/confluence2md/compare/v1.1.2...v1.2.0) (2026-07-04)


### Features

* add accurate dry-run mode for full and updates crawls ([#54](https://github.com/gkoos/confluence2md/issues/54)) ([1131f63](https://github.com/gkoos/confluence2md/commit/1131f63e082a94c36db11afb4cca1621687c4aff))

## [1.1.2](https://github.com/gkoos/confluence2md/compare/v1.1.1...v1.1.2) (2026-06-25)


### Bug Fixes

* only re-send Basic Auth on same-host attachment redirect ([#49](https://github.com/gkoos/confluence2md/issues/49)) ([c4a0436](https://github.com/gkoos/confluence2md/commit/c4a0436f22863cae443df7c8f8f3411ffbf95eb8))

## [1.1.1](https://github.com/gkoos/confluence2md/compare/v1.1.0...v1.1.1) (2026-06-16)


### Bug Fixes

* prevent panic when taskList or decisionList appears inside a table cell ([#45](https://github.com/gkoos/confluence2md/issues/45)) ([4fc15a4](https://github.com/gkoos/confluence2md/commit/4fc15a465df8d14fd62736363474859841b79628))

## [1.1.0](https://github.com/gkoos/confluence2md/compare/v1.0.0...v1.1.0) (2026-06-13)


### Features

* add follow_children config flag to crawl child pages via Confluence page tree (closes [#36](https://github.com/gkoos/confluence2md/issues/36)) ([#41](https://github.com/gkoos/confluence2md/issues/41)) ([3c9f5e4](https://github.com/gkoos/confluence2md/commit/3c9f5e4b497f7c95a688d5bc1c4e37319b864660))

## [1.0.0](https://github.com/gkoos/confluence2md/compare/v0.5.0...v1.0.0) (2026-06-13)


### ⚠ BREAKING CHANGES

* Confluence Data Center/Server is no longer on the roadmap. The converter now uses ADF exclusively, which is a Confluence Cloud-only format.

### Features

* document Confluence Cloud-only support, drop Data Center from roadmap ([#39](https://github.com/gkoos/confluence2md/issues/39)) ([dccc040](https://github.com/gkoos/confluence2md/commit/dccc0407a1ba12088a47fc816204f6bb9705839c))

## [0.5.0](https://github.com/gkoos/confluence2md/compare/v0.4.4...v0.5.0) (2026-05-30)


### Features

* add temporal, authorship, and hierarchy metadata ([#34](https://github.com/gkoos/confluence2md/issues/34)) ([ab45780](https://github.com/gkoos/confluence2md/commit/ab457805742ac01a0f9ad5451ee83b3ebcbc2439))

## [Unreleased]

### Added

* Page metadata enrichment for RAG use cases: temporal fields (created_at, last_modified_at), authorship (created_by, last_modified_by with account IDs), and hierarchy (confluence_parent_id)
* User display name resolution with in-memory caching via Confluence REST API v1
* Comment author display name resolution (previously only showed account IDs)
* Comprehensive metadata.json structure with temporal, authorship, and hierarchy information

## [0.4.4](https://github.com/gkoos/confluence2md/compare/v0.4.3...v0.4.4) (2026-05-27)


### Bug Fixes

* dead code removed ([#30](https://github.com/gkoos/confluence2md/issues/30)) ([21d310e](https://github.com/gkoos/confluence2md/commit/21d310ecfb83ba2d8e06dbc2a7f2554cb0dffdb0))

## [0.4.3](https://github.com/gkoos/confluence2md/compare/v0.4.2...v0.4.3) (2026-05-27)


### Bug Fixes

* respect context cancellation in crawler workers ([#28](https://github.com/gkoos/confluence2md/issues/28)) ([06f6f66](https://github.com/gkoos/confluence2md/commit/06f6f66a1d110280f2096ee9fb4e054385ff1ef3))

## [0.4.2](https://github.com/gkoos/confluence2md/compare/v0.4.1...v0.4.2) (2026-05-27)


### Bug Fixes

* use alphanumeric space key instead of numeric ID ([#26](https://github.com/gkoos/confluence2md/issues/26)) ([2c98703](https://github.com/gkoos/confluence2md/commit/2c98703a0f466d3e6f7fe156aefaed5c0f109c19))

## [0.4.1](https://github.com/gkoos/confluence2md/compare/v0.4.0...v0.4.1) (2026-05-26)


### Bug Fixes

* **docs:** remove stale unreleased section from changelog ([e4dfdd8](https://github.com/gkoos/confluence2md/commit/e4dfdd8be21380b283cb4ad497bf7425c7480083))
* **docs:** remove stale unreleased section from changelog ([a5c97c1](https://github.com/gkoos/confluence2md/commit/a5c97c1bfdb22109254fb72ef56f72d5dbac40fd))

## [0.4.0](https://github.com/gkoos/confluence2md/compare/v0.3.0...v0.4.0) (2026-05-26)


### Features

* **crawl:** add configurable queue size and fail-fast saturation handling ([5e2f757](https://github.com/gkoos/confluence2md/commit/5e2f7572adfe0bf5b3afdeea97d3ed60d9ffd42d))
* **crawl:** add configurable queue size and fail-fast saturation handling ([eeae036](https://github.com/gkoos/confluence2md/commit/eeae03671c246823d39ef3d91183336bd8578efa))

## [0.3.0](https://github.com/gkoos/confluence2md/compare/v0.2.0...v0.3.0) (2026-05-26)


### Features

* **http:** add transport-level retry and request-level rate limiting ([389e351](https://github.com/gkoos/confluence2md/commit/389e351ab94aed3a97fbf7f83dcc79ba29e196c9))
* **rate-limit:** enforce crawl RPM at HTTP transport level ([f79fc68](https://github.com/gkoos/confluence2md/commit/f79fc6827864ae0a5107e563cd3414b7b3d95535))
* **retry:** wire retry config and transport ([56a18a8](https://github.com/gkoos/confluence2md/commit/56a18a8ab9a9a1582154e596b773e951c1d2cc39))


### Bug Fixes

* **rate-limit:** apply per-attempt host-scoped limiting with concurrency burst ([4b231ed](https://github.com/gkoos/confluence2md/commit/4b231edd4636b89d39c84cf0eb5abc24cdbcab0d))

## [0.2.0](https://github.com/gkoos/confluence2md/compare/v0.1.3...v0.2.0) (2026-05-23)


### Features

* add markdown front matter and start index output ([8d8b028](https://github.com/gkoos/confluence2md/commit/8d8b028a559434797e7d34b6b6fca5ed85a6e1db))
* **export:** add deterministic markdown front matter ([325375c](https://github.com/gkoos/confluence2md/commit/325375cfd845090edd7e1f5901b9b84e70ebabaa))
* **index:** generate minimal start index from metadata ([ef101b8](https://github.com/gkoos/confluence2md/commit/ef101b8066498f3d2e84863338988beaf3fc0315))
* **metadata:** persist seed_page_ids at metadata root ([cdecb4e](https://github.com/gkoos/confluence2md/commit/cdecb4e037ff7c2703f810f822d85d887160f10f))

## [0.1.3](https://github.com/gkoos/confluence2md/compare/v0.1.2...v0.1.3) (2026-05-22)


### Bug Fixes

* **ci:** use golangci-lint v2 with golangci-lint-action v9 ([de904f7](https://github.com/gkoos/confluence2md/commit/de904f731f931d250ffdf1be408eb6ed13ecfe94))

## [0.1.2](https://github.com/gkoos/confluence2md/compare/v0.1.1...v0.1.2) (2026-05-22)


### Bug Fixes

* trigger release 0.1.2 pipeline ([30da4e2](https://github.com/gkoos/confluence2md/commit/30da4e22904a98273f91346a993f3e3b11aa1435))
* trigger release 0.1.2 pipeline ([dc4cc5e](https://github.com/gkoos/confluence2md/commit/dc4cc5e8e0f7204633cfb60fa2ade7cc4683384e))
* trigger release 0.1.2 pipeline ([7d02795](https://github.com/gkoos/confluence2md/commit/7d0279590c981e6889ac43d7f56bd6aa1dda6676))

## [0.1.1](https://github.com/gkoos/confluence2md/compare/v0.1.0...v0.1.1) (2026-05-22)


### Bug Fixes

* remove unnecessary nil checks and fix channel syntax (golangci-lint) ([d3c3138](https://github.com/gkoos/confluence2md/commit/d3c313891aca7a34600747b6e2a33e8244535e52))
* satisfy lint errors and modernize workflow actions ([12f9789](https://github.com/gkoos/confluence2md/commit/12f978984e4c92033f1f542ae7869a1736bb78be))

## [0.1.0] - 2026-05-22

### Added
- Initial `confluence2md` CLI release.
- Full crawl mode (seed + max-depth traversal) and incremental updates mode.
- Shared traversal engine with selective page re-processing and clean-page reuse.
- Confluence storage-format to Markdown conversion pipeline.
- Two-pass local link rewrite and metadata graph persistence (`metadata.json`).
- Attachment download/reference rewrite and comment fetch/append support.
- Completed vs successful crawl checkpoints with updates summary metrics.
- Operational/internal documentation and broad unit test coverage.

[0.4.0]: https://github.com/gkoos/confluence2md/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/gkoos/confluence2md/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/gkoos/confluence2md/compare/v0.1.3...v0.2.0
[0.1.3]: https://github.com/gkoos/confluence2md/compare/v0.1.2...v0.1.3
[0.1.2]: https://github.com/gkoos/confluence2md/compare/v0.1.1...v0.1.2
[0.1.1]: https://github.com/gkoos/confluence2md/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/gkoos/confluence2md/releases/tag/v0.1.0
