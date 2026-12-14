# MockCam リファクタリング計画

対象: `main` (de2288b)。外部から見た動作を変えずに、コードと構成を整理します。

## 1. 変えないもの

* REST API、MCP ツール、ONVIF の応答内容、RTSP の挙動
* `settings.json` の形式、環境変数、ポート
* 認証と権限の範囲（ONVIF の PRE_AUTH、管理画面は管理者のみ）

動作を変えたくなった箇所は、別の PR にします。

## 2. 現状の課題

| # | 課題 | 根拠 |
|---|---|---|
| A | ONVIF のリクエスト処理が 2 系統ある | 生の XML を `extractTagValue` で読む `Handle*` 系と、`node` ツリーを読む系が混在。Media は `media1()` で処理できなければ別の `switch` に落ちる |
| B | 権限の定義が分散している | `adminActions` / `userEventActions` / `preAuthDeviceActions` と、命名規則（`Get` で始まる）による判定 |
| C | 使われていない型がある | `internal/onvif/xml_types.go` の `SOAPEnvelope`、`PTZVector`、`MediaURI` など約 20 型が、他のファイルから参照されていない |
| D | コーデック名の解釈が分散している | `H265`/`HEVC`、`MJPEG`/`JPEG`、G.711 の別名を、`supervisor`、`onvif`、`config/validate`、UI がそれぞれ判定 |
| E | ファイルが大きく、役割が混ざっている | `media2.go` 662 行、`device_mgmt.go` 592 行、`supervisor.go` 565 行、`server.go` 559 行（認証・振り分け・PTZ 設定が同居） |
| F | 起動処理に詳細が漏れている | FFmpeg の機能調査 `ffmpegFeatures()` が `cmd/mockcam/main.go` にある |
| G | エージェント向けの文書が古い | `.github/copilot-instructions.md` は gortsplib v4、Profile S のみ、Tailwind/Alpine のまま。認証免除の説明も現状と違う。`AGENTS.md` に v4、リリース手順に alpine 3.22 が残る |
| H | 文書名と中身がずれている | `docs/onvif_profile_s.md` は、実際には ONVIF サービス全体の仕様書 |
| I | 検証スクリプトがリポジトリに無い | Profile S / T の操作チェック（179 件と 41 件）と実ストリーム確認は、一時フォルダーにだけある |

## 3. 進め方

1 段階を 1 PR にします。どの段階でも、`gofmt` / `go vet` / `go test -race` が通ることを条件にします。

### 段階 0: 安全網（最初にやる）

* 全 SOAP 操作の応答を固定するゴールデンテストを追加する（時刻や UUID は置き換えて比較）。
* 代表的なプロファイル（コーデック × CBR/VBR × ファイル/生成 × PTZ/OSD）の FFmpeg 引数を固定するテストを追加する。
* 権限の一覧表テストを追加する（レベル × サービス × 操作 → 可否）。
* 検証スクリプトをリポジトリに移す（例: `test/conformance/`）。一時フォルダーは消える可能性があるため、急ぎます。
* CI に `staticcheck` を追加し、指摘を確認する。

### 段階 1: 掃除（低リスク）

* 参照されていない XML 型を削除する (C)。
* `copilot-instructions.md` は `AGENTS.md` への案内と最小限の注意だけにし、二重管理をやめる (G)。
* `AGENTS.md` とリリース手順の古い記述を直す (G)。
* `onvif_profile_s.md` を `onvif_services.md` に改名し、リンクを直す (H)。
* テストだけが使う公開関数（`RunningTokens`、`StreamTokens`、`WithBinary`）を残すか決める。→ 残す（テストが読みやすくなり、実行時の影響もない）。

段階 0 と 1 は実施済みです。CI の `staticcheck` が指摘した 3 件は直し、以後は指摘があれば CI を失敗させます。

§2 の表は、段階 1 を行う前の状態です。

### 段階 2: ONVIF の振り分けを一本化（効果が最も大きい）

* リクエスト解析を `node` に統一し、`extractTagValue` と `parsePTZCoords` をなくす (A)。
* サービスごとに「操作名 → 処理、アクセス区分」の表を持ち、振り分けと権限を同じ場所にする (B)。
* 役目のなくなる `MediaHandler` / `DeviceHandler` を整理する。
* 注意: 権限はセキュリティに直結する。段階 0 の一覧表テストが変わらないことを確認する。

### 段階 3: コーデック知識の集約

* `config` に映像・音声コーデックの正規化を 1 か所作り、`supervisor`、`onvif`、`validate` から使う (D)。
* 保存される値は変えない（読み取り時に正規化する）。

### 段階 4: ファイル分割と配置

* `supervisor`: ワーカーの起動停止、無停止の切り替え、PTZ 制御、フィルターグラフ、エンコーダー引数に分ける (E)。
* `onvif`: `server.go` を認証・振り分け・SOAP 入出力に分け、`media2.go` を設定の種類ごとに分ける (E)。
* `ffmpegFeatures()` を `supervisor` に移す (F)。
* `web_test.go`（約 800 行）を `api_*.go` に対応して分ける。
* 移動だけの PR にして、中身の変更は混ぜない。

### 段階 5: 依存の形を整える

* `camera` が型アサーションで使う任意機能（切り替え、マルチキャスト）を、インターフェースに明示する。
* `web` の似たコンストラクター（`NewServer` / `NewServerWith`、`NewAPIHandler` / `newAPIHandler` / `NewAPIHandlerWith`）を減らす。

## 4. 今はやらないこと

* `internal/onvif` のパッケージ分割: 型の依存が多く、差分が大きい。段階 2 の後に改めて判断する。
* XML 生成を `encoding/xml` に置き換える: 応答が変わる危険に対して、得るものが小さい。
* UI（`app.js`、`i18n.js`）の作り直し: 刷新したばかりで、問題が出ていない。

## 5. 順番の提案

1. **今すぐ**: 段階 0 と段階 1。VMS の確認と競合しにくい。
2. **VMS 確認とリリースの後**: 段階 2 以降。VMS で見つかる修正が ONVIF に入る可能性が高く、先に大きく動かすと競合する。

## 6. 調査の範囲

ファイル構成、行数、主要ファイル、参照の検索で確認しました。計画の時点では静的解析ツールを実行していませんでした（段階 0 で CI に `staticcheck` を追加しました）。
