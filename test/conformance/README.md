# 実機相当の検証スクリプト

起動中の MockCam に対して、ONVIF と RTSP の動作を外側から確認するスクリプトです。Go の単体テスト（`go test ./...`）とは別で、CI では実行しません。Python 3 の標準ライブラリだけで動き、`streams.py` は Docker も使います。

**`conformance.py` は最後に再起動と工場出荷リセットを実行します。** 必ず使い捨てのコンテナに対して実行してください。

## 実行方法

リポジトリのルートで、検証用コンテナを起動します。パスワードはこのコンテナ専用のテスト値です。

```bash
docker build -t mockcam:conformance .
docker run -d --name mockcam-conformance \
  -p 127.0.0.1:28080:8080 -p 127.0.0.1:28554:8554 \
  -e MOCKCAM_PASSWORD=admin1234 -e MOCKCAM_RTP_PORT=8000 \
  mockcam:conformance
```

起動を数秒待ってから実行します。`conformance.py` は設定を初期化するため、最後に実行します。

```bash
python test/conformance/extra.py
python test/conformance/streams.py
python test/conformance/conformance.py
```

終わったら片付けます。

```bash
docker rm -f mockcam-conformance
docker rmi mockcam:conformance
```

## スクリプト

| ファイル | 内容 | 合否の判定 |
|---|---|---|
| `conformance.py` | Profile S / T の必須操作、認証、イベント、PTZ を SOAP で確認 | する（失敗があれば終了コード 1） |
| `extra.py` | `conformance.py` が呼ばない Media (ver10) の操作を確認 | する（失敗があれば終了コード 1） |
| `streams.py` | コーデックごとの配信、メタデータトラック、キーフレーム要求、OSD、マルチキャストを `ffprobe` で測定 | しない（測定値を人が読む） |
| `mockcam.py` | 上の 3 つが共有する関数 | — |

接続先などは環境変数で変更できます: `MOCKCAM_URL`、`MOCKCAM_USER`、`MOCKCAM_PASSWORD`、`MOCKCAM_CONTAINER`。
