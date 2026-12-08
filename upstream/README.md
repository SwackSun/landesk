# RustDesk source snapshot

| Directory | Public source |
| --- | --- |
| rustdesk | [RustDesk 1.5.3, commit 95cca3f661f635b3cc85c04935fe8d96d8f432ef](https://github.com/rustdesk/rustdesk/tree/95cca3f661f635b3cc85c04935fe8d96d8f432ef) |
| rustdesk/libs/hbb_common | [hbb_common, commit fae47e024dd83cef6aaecde0aa7d11731df11649](https://github.com/rustdesk/hbb_common/tree/fae47e024dd83cef6aaecde0aa7d11731df11649) |

Both directories contain the pinned upstream files, including the original notices. The hbb_common gitlink was expanded into ordinary files. The upstream .gitmodules file is retained as part of the snapshot. A normal clone includes both trees.

RustDesk's license is the [GNU Affero General Public License, version 3](rustdesk/LICENCE). Bundled components retain their own notices. The public WebSocket certificate and key under hbb_common/tests/data are upstream test fixtures.

The Linux package depends on a separately installed RustDesk. The 1.1.8 Linux and Zero packages include no Windows RustDesk service. LANDesk applies its Windows integration patch to a separate build copy when preparing that platform.
