# MockCam - 仮想ネットワークカメラエミュレーター

[English](README.md) | **日本語**

[![CI/CD Pipeline](https://github.com/miyabiver39/mockcam/actions/workflows/ci.yml/badge.svg)](https://github.com/miyabiver39/mockcam/actions)
[![Release](https://img.shields.io/github/v/release/miyabiver39/mockcam?include_prereleases&color=06b6d4)](https://github.com/miyabiver39/mockcam/releases)
[![License](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Go Version](https://img.shields.io/badge/Go-1.26%2B-00ADD8?logo=go)](go.mod)
[![Docker](https://img.shields.io/badge/Docker-Multi--Arch-2496ED?logo=docker)](Dockerfile)

`MockCam` は、VMS（ビデオ管理システム）や NVR、監視カメラ連携システムの開発・負荷検証のために設計された、高スケーラブルな**仮想ネットワークカメラエミュレーター**です。

Go による完全静的リンクバイナリと `gortsplib/v5` による 1:N ゼロコピー転送アーキテクチャにより、1 プロセスで **1,000 台以上の同時 RTSP 接続** を低負荷・低遅延に配信します。

---

## 🌟 主要機能ハイライト

* **🚀 1,000 台以上の超高スケーラブル配信**:
  * `gortsplib/v5` を採用し、FFmpeg からの RTP パケットをノンブロッキングにクライアントへファンアウト。
* **🎥 マルチプロファイル & ホットリロード**:
  * メインストリーム（1080p CBR）、サブストリーム（720p VBR）など複数プロファイルを独立管理。
  * 設定変更時は該当プロファイルのサブプロセスのみを安全にホットリロード（`SIGTERM` → 応答がなければ `Kill`）。他ストリームを一切中断させません。
  * FFmpeg が異常終了した場合は自動的に再起動します。
* **📷 実映像の JPEG スナップショット & MJPEG プレビュー**:
  * `GET /api/snapshot/{token}` は RTSP で実際に配信している映像の最新フレーム（テストパターン・時計・OSD 込み）を JPEG で返します。ONVIF `GetSnapshotUri` が返す URL です。
  * `GET /api/mjpeg/{token}` は同じフレームを `multipart/x-mixed-replace`（約 5 fps）でストリーミング。`<img>` タグや VMS の MJPEG カメラ入力にそのまま使えます（映像のみ、音声非対応）。
* **🎞️ テストパターン & オーバーレイ**:
  * 映像ソースは `testsrc2` / `smptebars` / `allrgb` / `mptestsrc` から選択、または動画ファイルをループ再生（`source_mode: "file"`）。
  * ミリ秒付き ISO 8601 時計、任意の OSD テキスト、センサーノイズ、VMS の動体検知テスト用の移動バウンディングボックスを重畳可能。
* **⏱️ 時報音声（ビープ / 117 読み上げ）**:
  * 880 Hz ビープ時報（`time_signal`）、無音（`silent`）、ホワイトノイズ（`noise`）、チャイム（`chime`）に加え、**117 時報の音声読み上げ**（`time_signal_ja` / `time_signal_en`）を搭載。
  * 日本語は Open JTalk（tohoku-f01 女声）、英語は espeak-ng / Windows SAPI で合成。10 秒ごとに次の時刻を読み上げ、毎秒「ピ・ポ・ピ・ポ・ピ・ポ・ピ・ピ・ピ／」（880/440 Hz のピップ、880 Hz のマーク音）を鳴らします（放送規格の再現ではなく、聞き心地を優先したデザイン）。
* **📡 ONVIF Profile T / Profile S 対応**（適合認定は未取得。[対応表](docs/onvif_profile_t.md) を参照）:
  * **WS-Discovery**: UDP 3702（マルチキャスト `239.255.255.250`）。Probe / Resolve / Hello / Bye、スコープ設定に対応。
  * **SOAP サービス群**: Device / Media / Media2 / PTZ / Imaging / DeviceIO / Events（PullPoint とプッシュ通知）。
  * **ストリーミング**: JPEG / H.264 / H.265 / G.711 / G.726 / AAC を RTP/UDP・RTP/TCP・RTSP over HTTP・マルチキャストで配信。ONVIF メタデータトラックにも対応。
  * **ONVIF からの設定**: メディアプロファイル、エンコーダー、画質、OSD テキスト（映像に反映）、3 段階の権限を持つユーザー。
  * **WS-Security UsernameToken**（PasswordDigest / PasswordText）に対応。ONVIF Device Manager や VMS/NVR、`onvif-zeep` が送る SOAP ヘッダー認証を HTTP Basic / Digest と併用できます。
* **🧭 リアルタイム PTZ 仮想ステートマシン**:
  * メモリ上で Pan/Tilt/Zoom 座標を管理。VMS からの PTZ 操作や Web UI からの操作をリアルタイムに処理。
  * Web ダッシュボードのパッドと WebSocket（`/ws`）で双方向リアルタイム同期。
  * PTZ は映像にも反映されます（デジタルの拡大・移動。ズームは最大 4 倍）。
  * PTZ プリセットの保存・呼び出し（`settings.json` に永続化。REST API / MCP / ONVIF `SetPreset` / `GotoPreset` で共有）。
* **💻 ビルドステップ不要の埋め込み Web ダッシュボード**:
  * フレームワークも CDN も使わないダッシュボードを `embed` で内包。閉じたネットワークでも動作し、7 言語に対応。
  * ライブ診断ログ（FFmpeg の stderr を含む）、接続中 RTSP クライアント一覧、設定のエクスポート / ファクトリーリセット、診断情報の一括エクスポート、サードパーティライセンス表示に対応。
* **📖 OpenAPI 3.1 + Scalar API リファレンス**:
  * 管理 API は [`docs/openapi.yaml`](docs/openapi.yaml) に記述され、`/openapi.yaml` で配信、`/api/docs` で対話的に閲覧できます。
* **🤖 MCP（Model Context Protocol）サーバー**:
  * AI エージェント（Claude Desktop / Claude Code / Cursor など）からカメラを操作できます。`/mcp`（Streamable HTTP）または `mockcam -mcp-stdio`。ツールは REST API と同じ動作で、`get_snapshot` は実映像の JPEG を画像として返します。

---

## 🚀 Quick Start

### 1. Docker Compose（推奨）

リポジトリ直下で以下のコマンドを実行するだけで即時起動します。

```bash
docker compose up -d
```

### 2. Docker Run（単体実行）

```bash
docker run -d \
  --name mockcam \
  -p 8554:8554 \
  -p 8080:8080 \
  -p 3702:3702/udp \
  -p 8000-8003:8000-8003/udp \
  -v $(pwd)/config:/config \
  -v $(pwd)/media:/media \
  -e MOCKCAM_PASSWORD='choose-a-password' \
  ghcr.io/miyabiver39/mockcam:latest
```

### 3. ローカルビルド & 実行 (Go 1.26+)

FFmpeg がインストールされている環境であれば、直接ビルド・実行も可能です。

```bash
# 依存関係取得
go mod download

# ビルド
go build -o mockcam ./cmd/mockcam

# 起動
./mockcam

# 設定ファイルのパスを明示する場合
./mockcam -config ./config/settings.json
```

> 設定ファイルの探索順は `-config` フラグ → 環境変数 `CONFIG_PATH` → 既定パス（Linux/macOS: `/config/settings.json`、Windows: `./config/settings.json`）です。ファイルが存在しない場合はデフォルト設定が自動生成されます。
>
> Windows では WS-Discovery のマルチキャスト待受に失敗することがありますが、警告ログのみで起動は継続します（RTSP / Web / SOAP は利用可能）。ローカル実行には `ffmpeg` が PATH に必要です。音声読み上げには Open JTalk（日本語）または espeak-ng / SAPI（英語）が必要で、無い場合はチャイムにフォールバックします。

---

## 🔐 LAN に公開する前に

* **認証**: ダッシュボード、REST API、WebSocket、MCP、スナップショット、RTSP、ONVIF はすべて同じユーザー名とパスワードを使います（`auth_type: none` にした場合を除く）。ブラウザはログイン画面から、API / MCP クライアントは HTTP Basic / Digest で認証します。公開されるのは `/healthz` とログイン画面だけです。ダッシュボード、REST API、MCP は管理者専用で、ONVIF の Operator / User アカウントはスナップショット（`/api/snapshot/`）の取得だけができます。
* **初期パスワード**: 新規インストールではユーザー名 `admin` とランダムなパスワードが作られ、起動ログに 1 回だけ表示されます（`docker compose logs mockcam`）。`MOCKCAM_USER` / `MOCKCAM_PASSWORD` で指定することもできます。以前の版で作った `settings.json` は、そのパスワードのまま使われます。`admin1234` のままだとダッシュボードに警告が出ます。
* **暗号化なし**: HTTP と RTSP は平文です。信頼できるネットワーク内で使い、インターネットには公開しないでください。
* **自動検出**: WS-Discovery はマルチキャストのため、Docker のブリッジネットワークからは LAN に届きません。Linux では `docker compose -f compose.lan.yml up -d`（ホストネットワーク）を使ってください。Docker Desktop の場合は ONVIF クライアントにサービスアドレスを手入力します。

| 環境変数 | 用途 |
|---|---|
| `MOCKCAM_USER` / `MOCKCAM_PASSWORD` | 新規インストール時の認証情報 |
| `MOCKCAM_PUBLIC_HOST` | クライアントに通知するホスト名・IP（NAT やコンテナの場合） |
| `MOCKCAM_PUBLIC_HTTP_PORT` / `MOCKCAM_PUBLIC_RTSP_PORT` | ポートを読み替えて公開するときに通知するポート |
| `MOCKCAM_RTP_PORT` | RTSP over UDP の RTP ポート（RTCP は次の番号、マルチキャストはその次の 2 つ）。`0` で UDP とマルチキャストを無効化。既定は `8000`、Docker イメージでは `0` |
| `MOCKCAM_MEDIA_DIR` | 映像ファイルを置くディレクトリ（既定 `/media`、Windows は `./media`） |
| `CONFIG_PATH` | 設定ファイルのパス |

---

## 📡 接続方法ガイド

### 1. Web 管理ダッシュボード
ブラウザで以下の URL を開き、ログインします。
```text
http://localhost:8080
```
* **モニター**: チャンネル一覧（稼働・異常の表示）、実映像、再生 URL のコピー、PTZ 操作とプリセット、映像・音声・重ね表示の設定。設定は「適用」で該当チャンネルだけがホットリロードされます。FFmpeg が停止を繰り返すと、そのエラー内容が表示されます。
* **ログ / 接続**: システムログと FFmpeg の出力、接続中の RTSP セッション。
* **システム**: 認証方式とパスワード、設定と診断データの書き出し、初期化、ライセンス、API リファレンス。

### 2. VLC / ffplay での直接視聴

ユーザー名とパスワードを指定してストリームを開きます（`PASSWORD` は自分のパスワードに置き換えてください）。TCP は常に使えます。UDP はネイティブ起動と `compose.lan.yml` で使えます。Docker イメージでは既定で無効にしていて、プレイヤーは TCP に切り替わります。

```bash
# メインストリーム (1080p 30fps CBR)
ffplay rtsp://admin:PASSWORD@localhost:8554/live/Profile_1

# サブストリーム (720p 15fps VBR)
ffplay rtsp://admin:PASSWORD@localhost:8554/live/Profile_2
```

### 3. JPEG スナップショット / MJPEG

```bash
# 現在の映像を 1 枚の JPEG で取得（RTSP クライアントが見ているものと同じ）
curl -u admin:PASSWORD -o snap.jpg http://localhost:8080/api/snapshot/Profile_1

# MJPEG ストリーム（約 5 fps）。ブラウザや VMS の「MJPEG カメラ」入力に
ffplay http://admin:PASSWORD@localhost:8080/api/mjpeg/Profile_1
```

レスポンスヘッダー `X-MockCam-Source` は、エンコーダのフレームなら `live`、ワーカーがまだフレームを出していない間（起動直後や FFmpeg 不在時）は `synthetic` になります。

### 4. VMS / ONVIF Device Manager での探索
1. 同一ネットワーク内の VMS や `ONVIF Device Manager (ODM)` を起動。
2. WS-Discovery（UDP 3702）により自動的に `MockCam` が一覧に表示されます。
3. 手動追加する場合のサービスアドレス:
   ```text
   http://<Host-IP>:8080/onvif/device_service
   ```
4. 認証: MockCam のユーザー名とパスワード。SOAP ヘッダーの WS-Security UsernameToken（ODM や多くの VMS が使用）と HTTP Basic / Digest のどちらでも認証できます。`GetSnapshotUri` は上記の JPEG エンドポイントを返します。
5. イベントは PullPoint または `Subscribe` で受け取れます。`enable_motion_box` が有効な間は動体アラームを模擬発生させ、`POST /api/events/alarm` で動体・改ざんアラームを任意に発生させることもできます。
6. コンテナイメージでは RTSP の UDP / マルチキャストは既定で無効です。`MOCKCAM_RTP_PORT=8000` を指定し、`network_mode: host` で起動してください（`compose.lan.yml` は両方設定済み）。
7. `PasswordDigest` トークンはクライアントと MockCam の時刻差が 5 分以内である必要があります。`GetSystemDateAndTime` は認証不要なので、クライアントはまず時刻を同期できます。

### 5. MCP（AI エージェント）

Streamable HTTP — MCP クライアントの設定に追加:

```json
{
  "mcpServers": {
    "mockcam": {
      "type": "http",
      "url": "http://localhost:8080/mcp",
      "headers": { "Authorization": "Basic <base64 of user:password>" }
    }
  }
}
```

stdio — クライアントが MockCam 自体を起動する形（セッションの間カメラが動き続け、ログは stderr へ）:

```json
{
  "mcpServers": {
    "mockcam": { "command": "mockcam", "args": ["-mcp-stdio", "-config", "./config/settings.json"] }
  }
}
```

ツール: `get_status`, `get_stream_urls`, `list_profiles`, `get_profile`, `create_profile`, `update_profile`, `delete_profile`, `get_config`, `update_server_config`, `factory_reset`, `get_ptz`, `ptz_move`, `list_ptz_presets`, `save_ptz_preset`, `goto_ptz_preset`, `delete_ptz_preset`, `get_snapshot`, `list_clients`, `get_logs`, `set_log_level`。
リソース: `mockcam://config`, `mockcam://status`, `mockcam://logs`, `mockcam://licenses`, `mockcam://openapi`, `mockcam://snapshot/{token}`。

---

## ⚙️ 設定仕様 (`settings.json`)

設定ファイルは `/config/settings.json`（Windows では `./config/settings.json`、または `-config` フラグ / 環境変数 `CONFIG_PATH` で指定したパス）に保存されます。Web UI・REST API・MCP から変更した内容は即座に同ファイルへ書き戻されます。

初回起動時に自動生成されるデフォルト設定（メイン / サブの 2 プロファイル）:

```json
{
  "server": {
    "rtsp_port": 8554,
    "http_port": 8080,
    "onvif_port": 3702,
    "auth_type": "digest",
    "auth_user": "admin",
    "auth_pass": "(random on first start)",
    "device_info": {
      "manufacturer": "MockCam Standard",
      "model": "MC-Pro-S",
      "firmware_version": "1.6.0",
      "serial_number": "MC2026090001",
      "hardware_id": "v1.0"
    }
  },
  "profiles": [
    {
      "token": "Profile_1",
      "name": "MainStream-CBR-1080p",
      "source_mode": "generate",
      "source_path": "",
      "video": {
        "codec": "H264",
        "resolution": { "width": 1920, "height": 1080 },
        "framerate": 30,
        "gop_size": 30,
        "bitrate_mode": "CBR",
        "bitrate_limit_kbps": 4000,
        "quality": 5,
        "show_clock": true,
        "enable_noise": false,
        "enable_motion_box": false
      },
      "audio": {
        "enabled": true,
        "mode": "time_signal",
        "codec": "AAC",
        "bitrate_kbps": 128,
        "sample_rate": 44100
      }
    },
    {
      "token": "Profile_2",
      "name": "SubStream-VBR-720p",
      "source_mode": "generate",
      "source_path": "",
      "video": {
        "codec": "H264",
        "resolution": { "width": 1280, "height": 720 },
        "framerate": 15,
        "gop_size": 30,
        "bitrate_mode": "VBR",
        "bitrate_limit_kbps": 1000,
        "quality": 3,
        "show_clock": true,
        "enable_noise": false,
        "enable_motion_box": false
      },
      "audio": {
        "enabled": true,
        "mode": "silent",
        "codec": "AAC",
        "bitrate_kbps": 64,
        "sample_rate": 44100
      }
    }
  ],
  "ptz": {
    "enabled": true,
    "node_token": "PTZNode_1",
    "pan": 0,
    "tilt": 0,
    "zoom": 0
  }
}
```

### 設定項目一覧

#### `server`

| キー | 説明 | デフォルト値 |
|---|---|---|
| `rtsp_port` | RTSP サーバー待受ポート | `8554` |
| `http_port` | Web UI, REST API, SOAP, MCP 待受ポート | `8080` |
| `onvif_port` | WS-Discovery マルチキャストポート | `3702` |
| `rtp_port` | RTP/RTCP 用 UDP ポート（ユニキャストとマルチキャストで連続 4 ポート）の先頭。`MOCKCAM_RTP_PORT` で上書きでき、`0` で UDP を無効化 | `8000` |
| `auth_type` | 認証方式 (`digest`, `basic`, `none`)。RTSP、ONVIF、Web / API / MCP に適用 | `digest` |
| `auth_user` / `auth_pass` | 認証ユーザー名 / パスワード。API はパスワードを返さない | `admin` / 初回起動時にランダム生成 |
| `log_level` | ログ出力レベル (`DEBUG`, `INFO`, `WARN`, `ERROR`)。省略時は `INFO` | （省略） |
| `device_info.*` | ONVIF `GetDeviceInformation` で返すメーカー・モデル・ファームウェア・シリアル・ハードウェア ID。`firmware_version` は常に稼働中の MockCam バージョンに同期される | 上記参照 |

#### `profiles[]`

| キー | 説明 | デフォルト値 |
|---|---|---|
| `token` | プロファイル識別子（`[A-Za-z0-9_-]{1,64}`）。RTSP パス `/live/<token>` および ONVIF プロファイルトークンになる | `Profile_1` |
| `name` | 表示名 | `MainStream-CBR-1080p` |
| `source_mode` | `generate`（FFmpeg のテストパターン生成）または `file`（動画ファイルをループ再生） | `generate` |
| `source_path` | `file` モード時の動画ファイル。メディアディレクトリ内に限る（相対パス可）。存在しない場合は `generate` にフォールバック。解像度と FPS はプロファイルの設定に変換される | `""` |
| `video.codec` | 映像コーデック (`H264`, `H265`, `MJPEG`（幅と高さは 8 の倍数で 2040 以下）, `VP9`, `AV1`)。AV1 は配信側・再生側とも FFmpeg 8 以降などが必要（Docker イメージは対応済み） | `H264` |
| `video.resolution` | `width` / `height` | `1920x1080` |
| `video.framerate` | フレームレート (fps) | `30` |
| `video.gop_size` | GOP 長（キーフレーム間隔） | `30` |
| `video.bitrate_mode` | ビットレート制御 (`CBR`, `VBR`) | `CBR` |
| `video.bitrate_limit_kbps` | ビットレート上限 (kbps)。CBR では固定値、VBR では `maxrate` | `4000` |
| `video.quality` | 予約項目（現在のエンコード処理では未使用） | `5` |
| `video.pattern` | テストパターン (`testsrc2`, `smptebars`, `allrgb`, `mptestsrc`)。`generate` モードのみ | `testsrc2` |
| `video.osd_text` | 左上に重畳する任意の OSD テキスト | `""` |
| `video.show_clock` | ISO 8601 形式のミリ秒付き時計を画面下部に描画 | `true` |
| `video.enable_noise` | センサーノイズ（グレイン）を付加 | `false` |
| `video.enable_motion_box` | 動体検知テスト用の赤い移動バウンディングボックスを描画 | `false` |
| `audio.enabled` | 音声トラックの有無 | `true` |
| `audio.mode` | 音声モード (`time_signal`: 880Hz ビープ時報, `time_signal_ja` / `time_signal_en`: 117 音声読み上げ + 時報音, `silent`: 無音, `noise`: ホワイトノイズ, `chime`: チャイム, `source`: ファイルの音声) | `time_signal` |
| `audio.codec` | 音声コーデック (`AAC`, `G711A`(PCMA), `G711U`(PCMU), `G726`) | `AAC` |
| `audio.bitrate_kbps` / `audio.sample_rate` | 音声ビットレート (kbps) / サンプリングレート (Hz) | `128` / `44100` |

#### `onvif`

ONVIF クライアントが書き込む設定（ユーザー、スコープ、ネットワーク、メディアプロファイル、画質、OSD、メタデータ、マルチキャスト宛先）です。通常は手で編集する必要はありません。ネットワーク設定は仮想で、保存して返すだけでホストには適用されません。

#### `ptz`

| キー | 説明 | デフォルト値 |
|---|---|---|
| `enabled` | PTZ サービスの有効化 | `true` |
| `node_token` | ONVIF PTZ ノードトークン | `PTZNode_1` |
| `pan` / `tilt` | 仮想座標（`-1.0`〜`1.0`）。移動のたびに現在値が保存される | `0` |
| `zoom` | 仮想ズーム（`0.0`〜`1.0`） | `0` |
| `speed` | 予約項目（現在未使用。ContinuousMove は速度ベクトル × 10%/秒 で座標を更新） | （省略） |
| `presets[]` | 保存済みプリセット `{ "name", "pan", "tilt", "zoom" }` の配列。Web UI / `/api/ptz/presets` / MCP から管理 | （省略） |

---

## 🔊 117 時報（音声読み上げ）の仕組み

`audio.mode` を `time_signal_ja` / `time_signal_en` にすると、FFmpeg は内部 HTTP エンドポイント `/api/audio/timesignal?lang=ja|en` から 48 kHz / 16-bit / mono の PCM を受け取ります。1 分間のタイムラインは次のとおりです。

| 秒 (10 秒ブロック内) | 内容 |
|---|---|
| `:01` 〜 `:03` | 次の 10 秒マークの時刻を読み上げ（例:「25分30秒をお知らせします」、毎分 `:00` は「午後3時25分をお知らせします」） |
| `:01` `:03` `:05` | 「ピ」880 Hz ピップ（100 ms） |
| `:02` `:04` `:06` | 「ポ」440 Hz ピップ（100 ms） |
| `:07` `:08` `:09` | 「ピ・ピ・ピ」880 Hz 予報音 |
| `:00` | 「／」880 Hz マーク音（800 ms、ベル状の減衰） |

すべての音の立ち上げ・立ち下げはレイズドコサインでクリック音がなく、ミックス後もクリップしません。

### Open JTalk のパラメータ方針

同梱の HTS 音声モデル（tohoku-f01 / nitech）は **48 kHz** で学習されています。`-s` でサンプルレートだけを変更すると、メルケプストラムの周波数ワープ係数（`-a`）と整合しなくなり、スペクトル包絡が歪んで不自然な（こもった・不気味な）声になります。v1.4.0 からは次の方針に統一しました。

* `open_jtalk -x <dic> -m <voice> -r 1.00 -ow <wav>` のみを渡し、サンプルレート・α・ピッチ（`-fm`）はモデル既定値を使う
* WAV は Go 側で RIFF チャンクを正しくパースし、必要な場合のみリサンプリング
* 無音トリミング・10 ms フェード・ピーク正規化（-4.4 dBFS）を施し、時報音と混合してもクリップしない

TTS エンジンの検出順序は Open JTalk（日本語） → Windows SAPI → espeak-ng → チャイム（フォールバック）です。辞書・音声モデルの場所は環境変数 `MOCKCAM_OPENJTALK_DIC` / `MOCKCAM_OPENJTALK_VOICE` で上書きできます。

---

## ⚡ 性能チューニングガイド（1,000台以上の高負荷接続時）

1,000台以上のクライアントを同時接続して負荷検証を行う場合は、OS（Linux ホスト）のカーネルパラメータおよびファイルディスクリプタの上限を調整してください。

### 1. ファイルディスクリプタ上限（FD）の拡張
`/etc/security/limits.conf` に以下を追加:
```text
* soft nofile 65535
* hard nofile 65535
```
または Docker コンテナ起動時に `--ulimit nofile=65535:65535` を指定。

### 2. ネットワークソケット & カーネルパラメータ
`/etc/sysctl.conf` に以下を追加して `sysctl -p` を実行:
```ini
# ソケット受信キューの拡張
net.core.somaxconn = 65535

# SYN backlog キューの拡張
net.ipv4.tcp_max_syn_backlog = 8192

# ポート枯渇を防ぐためのローカルポート範囲拡大
net.ipv4.ip_local_port_range = 1024 65535

# TIME_WAIT ソケットの再利用
net.ipv4.tcp_tw_reuse = 1

# 送受信バッファの拡大
net.core.rmem_max = 16777216
net.core.wmem_max = 16777216
```

---

## 📖 詳細ドキュメント

* [OpenAPI 3.1 仕様](docs/openapi.yaml) — `/openapi.yaml` で配信、`/api/docs`（Scalar）で閲覧
* [REST API & WebSocket 仕様書](docs/rest_api.md)
* [ONVIF Profile T / S 対応表](docs/onvif_profile_t.md)
* [ONVIF サービス仕様書](docs/onvif_profile_s.md)
* [AI コーディングエージェント向け開発ガイド](AGENTS.md)（Claude Code は `CLAUDE.md`、GitHub Copilot は `.github/copilot-instructions.md` 経由で参照）

---

## 📄 ライセンス

本ソフトウェアは [MIT License](LICENSE) の下で公開されています。

### サードパーティライブラリ・データセット

本ソフトウェアには、以下のサードパーティコンポーネントが含まれています。同じ一覧は Web ダッシュボードの「システム」タブおよび `GET /api/licenses` からも参照できます（`internal/licenses` が単一の情報源です）。

| コンポーネント | ライセンス | 著作権者 |
|---|---|---|
| [gortsplib/v5](https://github.com/bluenviron/gortsplib) | MIT License | bluenviron |
| [gorilla/websocket](https://github.com/gorilla/websocket) | BSD-2-Clause License | The Gorilla WebSocket Authors |
| [google/uuid](https://github.com/google/uuid) | BSD-3-Clause License | Google LLC |
| [modelcontextprotocol/go-sdk](https://github.com/modelcontextprotocol/go-sdk), google/jsonschema-go | MIT License | The Go MCP SDK Authors / The Go JSON Schema Authors |
| [pion/rtp](https://github.com/pion/rtp), [pion/rtcp](https://github.com/pion/rtcp), pion/sdp, pion/srtp, pion/transport | MIT License | The Pion community |
| [bluenviron/mediacommon](https://github.com/bluenviron/mediacommon) | MIT License | bluenviron |
| segmentio/encoding, yosida95/uritemplate | MIT / BSD-3-Clause License | Segment.io, Inc. / Kohei YOSHIDA |
| go.yaml.in/yaml/v3 | MIT / Apache-2.0 License | Kirill Simonov, Canonical Ltd |
| golang.org/x/net, x/sys, x/sync, x/time, x/oauth2, Go 標準ライブラリ | BSD-3-Clause License | The Go Authors |
| [Scalar API Reference](https://github.com/scalar/scalar)（CDN、`/api/docs`） | MIT License | Scalar |
| [FFmpeg](https://ffmpeg.org/)（外部プロセスとして起動） | GPL-2.0-or-later / LGPL-2.1-or-later | the FFmpeg developers |
| [espeak-ng](https://github.com/espeak-ng/espeak-ng)（外部プロセスとして起動） | GPL-3.0-or-later | eSpeak NG contributors |
| [Open JTalk](https://open-jtalk.sourceforge.net/) | Modified BSD License | Copyright (C) 2008-2016 Nagoya Institute of Technology |
| [HTS Engine API](https://hts-engine.sourceforge.net/) | Modified BSD License | Copyright (C) 2001-2015 Nagoya Institute of Technology / Tokyo Institute of Technology |
| NAIST-jdic (open_jtalk_dic_utf_8-1.11) | BSD-3-Clause License | Copyright (C) 2009 Nara Institute of Science and Technology |
| HTS Voice tohoku-f01-neutral | [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/) | Tohoku University, Graduate School of Information Sciences |
| [DejaVu Fonts](https://dejavu-fonts.github.io/) | Bitstream Vera License / Public Domain | Bitstream, Inc. / DejaVu contributors |

> **HTS Voice tohoku-f01-neutral (CC BY 4.0) Attribution**:
> This product uses the HTS voice model `tohoku-f01-neutral` created by the Tohoku University, Graduate School of Information Sciences, licensed under the [Creative Commons Attribution 4.0 International License](https://creativecommons.org/licenses/by/4.0/).
