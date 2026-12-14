# GitHub Copilot 向けリポジトリ指針 — MockCam

開発ガイドはリポジトリ直下の [`AGENTS.md`](../AGENTS.md) にまとめています。構成、開発コマンド、設計上の決まりごと、コーディング規約、テスト方針はそちらに従ってください。内容の二重管理を避けるため、このファイルには要点だけを置きます。

- テストは FFmpeg やネットワーク待受なしで動くようにする。CI は `gofmt` / `go vet` / `go mod tidy` / `govulncheck` / `go test -race` を必須にしている。
- 認証を免除する範囲（ループバックからの publish、ONVIF Core で PRE_AUTH の操作、`publicPaths`）を広げない。
- API や ONVIF の操作を変えたら `docs/` と Web UI も更新する。`README.md`（英語）と `README.jp.md`（日本語）は同期させる。
- コミットは Conventional Commits。
