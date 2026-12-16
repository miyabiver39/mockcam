# ONVIF Profile T 対応状況 (`MockCam`)

Profile T (v1.0) と Profile S (v1.3) の必須機能、および MockCam が備える機能に対する条件付き必須機能の対応状況をまとめる。Profile S は 2027-03-31 でサポートが終了するため、下位互換として提供する。

> **注意**: MockCam は ONVIF の適合認定を取得していない。ONVIF Device Test Tool や実機の VMS / NVR による確認は行っていない。以下は仕様書の要件表に沿った実装と、独自の検証スクリプトによる確認結果である。

## 1. サービス

| サービス | エンドポイント |
|---|---|
| Device | `/onvif/device_service` |
| Media (ver10, Profile S) | `/onvif/media_service` |
| Media2 (ver20, Profile T) | `/onvif/media2_service` |
| PTZ | `/onvif/ptz_service` |
| Imaging | `/onvif/imaging_service` |
| DeviceIO | `/onvif/deviceio_service` |
| Events | `/onvif/event_service`（購読ごとに `/onvif/subscription/<id>`） |

## 2. 機能対応表

| 機能 | S | T | 対応内容 |
|---|:-:|:-:|---|
| 認証 | ✔ | ✔ | WS-UsernameToken、HTTP Digest、RTSP Digest（HTTP トンネル含む） |
| 認証不要の操作 | ✔ | ✔ | ONVIF Core で PRE_AUTH に区分される操作（[サービス仕様書](onvif_services.md) §2.2） |
| ユーザー管理 | ✔ | ✔ | `GetUsers` / `CreateUsers` / `SetUser` / `DeleteUsers`。権限は Administrator / Operator / User |
| ケイパビリティ | ✔ | ✔ | `GetCapabilities`、`GetServices`、各 `GetServiceCapabilities`、`GetWsdlUrl` |
| Discovery | ✔ | ✔ | Probe / Resolve / Hello / Bye、探索モード、スコープの取得・設定（`Profile/Streaming`、`Profile/T`） |
| ネットワーク設定 | ✔ | ✔ | ホスト名、DNS、NTP、インターフェース、プロトコル、デフォルトゲートウェイ（仮想設定。§4） |
| システム | ✔ | ✔ | 機器情報、日時の取得・設定、ファクトリーリセット、再起動 |
| イベント | ✔ | ✔ | PullPoint、Basic Notification（`Subscribe` / `Notify`）、`Renew` / `Unsubscribe` / `SetSynchronizationPoint`、TopicFilter、MessageContent フィルター |
| メディアプロファイル | ✔ | ✔ | 作成・削除、構成の追加・削除（最大 32）。`settings.json` のストリームは固定プロファイル |
| 映像エンコーダー | ✔ | ✔ | JPEG / H.264 (Baseline) / H.265 (Main)。取得・選択肢・設定 |
| 音声 | ✔ | ✔ | G.711 µ-law / A-law、G.726、AAC。ソース・エンコーダー構成の取得・選択肢・設定 |
| メタデータ | ✔ | ✔ | PTZ 状態とイベントを RTP（`vnd.onvif.metadata`）で配信 |
| ストリーミング | ✔ | ✔ | RTP/UDP、RTP/RTSP/TCP、RTSP over HTTP、UDP マルチキャスト、`StartMulticastStreaming` |
| キーフレーム要求 | ✔ | ✔ | `SetSynchronizationPoint`。後継の FFmpeg を起動してから切り替えるため映像は途切れない（反映まで約 1 秒、3 秒以内の連続要求はまとめる） |
| Imaging | | ✔ | 明るさ・コントラスト・彩度・シャープネス（映像に反映） |
| OSD | | ✔ | テキスト（固定文字列・日付・時刻）。最大 8 |
| スナップショット | | ✔ | `GetSnapshotUri` |
| 動体・改ざん検知 | | ✔ | `MotionAlarm`、`ImageTooDark` / `TooBright` / `TooBlurry` / `GlobalSceneChange`（模擬。§3） |
| PTZ | ✔ | ✔ | 絶対・相対・連続移動（`Timeout` 対応）、プリセット、ホーム、ノード・構成 |

## 3. アラームの発生条件

* 動体: いずれかのプロファイルで `video.enable_motion_box` が有効なら、20 秒ごとに 10 秒間 `MotionAlarm` を発生させる。
* 画像の暗さ・明るさ: Imaging の明るさを 10 以下 / 90 以上にすると発生する。
* 任意の操作: `POST /api/events/alarm`（[REST API](rest_api.md) 参照）。

## 4. 制限事項

* **ネットワーク設定は仮想**で、値を保存して返すだけでコンテナの設定は変わらない。HTTP / RTSP ポートは `server` 設定でのみ変更できる。
* 未対応（条件付き必須で、MockCam が該当機能を持たないもの）: HTTPS、音声出力・バックチャネル、アナリティクス、フォーカス、リレー・デジタル入力、補助コマンド、IP アドレスフィルター、Dynamic DNS、Zero Configuration、映像ソースモード、JPEG の RTP ヘッダー拡張。
* Media (ver10) は H.265 を表現できないため、H.265 のプロファイルには映像エンコーダー構成が含まれない。Media2 を使用する。
* REST API・ダッシュボード・MCP は管理者アカウントのみ利用できる。ONVIF の Operator / User アカウントは `GetSnapshotUri` が返す `/api/snapshot/` の取得だけが可能。
* コンテナイメージでは RTP/UDP とマルチキャストは既定で無効（`MOCKCAM_RTP_PORT=0`）。Profile T の UDP 配信を使うには `compose.lan.yml`（`MOCKCAM_RTP_PORT=8000`、ホストネットワーク）で起動する。ポートは 8000–8003/udp。マルチキャストは通常 Docker のブリッジネットワークを越えないため、`network_mode: host` を使用する。

## 5. 検証

* `go test ./...`（FFmpeg 不要）
* **独立 ONVIF クライアントによる適合チェック**（`internal/onvifcheck`）。サーバー内部の型を使わず、SOAP 1.2 / WS-UsernameToken を実 TCP で送る 35 項目（Core の事前認証操作、認証の成否、Device / Media / Media2 / PTZ / Imaging / Events、SOAP フォールト）。`go test ./internal/onvifcheck` でプロセス内のサーバーに対して実行できる。起動中の機器に対しては次のとおり（FFmpeg 不要の項目は `-readonly` で状態を変えずに実行できるため、他社の実機にも使える）。

```bash
go run ./cmd/onvifcheck -url http://127.0.0.1:8080 -user admin -pass <password> [-rtsp] [-readonly]
```
* Docker コンテナに対して、必須操作の SOAP 応答、4 種の RTSP トランスポート、JPEG / H.264 / H.265、G.711 / G.726 / AAC、メタデータ、キーフレーム要求中の連続性を確認。
