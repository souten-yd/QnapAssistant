# QnapAssistant

QNAP NAS向けの軽量AI/音声アシスタントQPKGです。初期ターゲットは **QNAP TS-253Be / Intel Celeron J3455 / x86_64** です。

## 特徴

- QTS App Centerへ手動インストールできる `.qpkg`
- OpenAI互換API: `http://<NAS-IP>:11435/v1/`
- LLMを **Local Qwen/llama.cpp** と **OpenRouter** から選択可能
- OpenRouter primary model + ordered fallback models、provider routing、price ceiling、reasoning等を設定可能
- OpenRouter API Keyは通常設定とは分離し、0600のsecretファイルへ保存。GET API/UIへキー本体を返さない
- LLM / ASR / TTSごとに **auto-unload ON/OFF と idle timeoutを独立設定**
- Web設定UI: `http://<NAS-IP>:11435/`
- `/share/Public` にある別GGUFの選択・追加ダウンロード
- ローカル既定モデル: 公式 `Qwen3-0.6B-Q8_0.gguf`
- Qwen3 ThinkingはLocal Qwen専用設定として OFF / ON / passthroughを切替可能
- M5GO向け ASR → LLM → TTS と multipart逐次音声ストリーミング
- `session_id` による長期音声会話履歴
- GitHub ActionsでQPKGを自動生成（重いllama.cpp再ビルドは通常行わない）

## LLM provider

### Local Qwen / llama.cpp

```text
LLM_PROVIDER=local
MODEL_PATH=/share/Public/Qwen3-0.6B-Q8_0.gguf
LLM_AUTO_UNLOAD=0
LLM_IDLE_TIMEOUT_SECONDS=300
```

`LLM_AUTO_UNLOAD=0` は常駐、`1` は指定秒数のアイドル後にローカルllama.cppを停止します。生成中のstreamはactive requestとして保護され、途中でアンロードされません。

### LAN からのベンチマーク（v0.7.0）
LAN の PC から `POST /api/remote/bench` で、モデル・スレッド・文脈・prompt cache・CPU/内蔵GPU・MTP を変えて速さを測れます（token 不要・LAN の私的アドレスだけ・「遠隔の操作」のスイッチで閉じる。流している間はほかの LLM の要求が待たされ、終わるともとのモデルと設定に戻ります）。詳しくは `docs/REMOTE.md`。

### 内蔵GPU（Vulkan・実験的）

```text
LLM_DEVICE=auto     # auto（既定）/ cpu / gpu
GPU_LAYERS=all      # all または層の数（0 で GPU に載せない）
```

QPKG にはCPU版（静的）に加えて Vulkan 版 llama-server（`bin/vulkan/`・Mesa ANV と glibc 同梱）が入っています。`auto` は内蔵GPU（`/dev/dri/renderD*` と Vulkan の実デバイス）を確認でき次第それを使い、使えない・起動に失敗したときはCPU版へ自動で戻ります。`gpu` は使えなければ起動しません。使ったデバイスは `llama-server.log` の先頭行（`[qnap-assistant] llama-server device=...`）と「診断」の自己診断で確認できます。

注意：TS-253Be のGPUはCPUとメモリを共有するため、生成（tok/s）は帯域で決まりCPUとあまり変わらない可能性があります。効くのは主に入力の読み込み（prompt）側です。必ず `llama-bench`・実リクエストでCPU（`LLM_DEVICE=cpu`）と比べてください。

### OpenRouter

```text
LLM_PROVIDER=openrouter
OPENROUTER_MODEL=openrouter/free
OPENROUTER_FALLBACK_MODELS=
```

API Keyは `config.env` には書きません。Web UIまたは次のAPIで設定します。

```text
PUT    /api/openrouter/key
GET    /api/openrouter/key       # configured/fingerprintのみ
DELETE /api/openrouter/key
GET    /api/openrouter/models?free=1
POST   /api/openrouter/test      # 既定はopenrouter/free + 8 tokens
```

モデル一覧、複数モデルfallback、providerの price/throughput/latency sort、provider only/ignore、data collection、ZDR、price ceiling、temperature/top_p/reasoningなどをWeb UIから変更できます。

詳細: [`docs/LLM_PROVIDERS.md`](docs/LLM_PROVIDERS.md)

> OpenRouterを有料モデルで利用する場合、QnapAssistantの管理/OpenAI互換APIへ到達できるクライアントはAPI利用料金を発生させられます。現在のQnapAssistantにはアプリ独自の認証層がないため、信頼できるLAN/Tailscale等に公開範囲を限定してください。

## Voice Pipeline

M5GOなどのクライアントは録音・発話終了判定・表示・音声再生を担当し、QNAP側で **ASR → LLM → TTS** を処理します。LLMだけはLocal/OpenRouterを切り替えられます。

```text
M5GO utterance
   ↓
SenseVoiceSmall INT8 (ASR)
   ↓
Local Qwen3-0.6B  または  OpenRouter model(s)
   ↓
Piper Plus (primary TTS) / Supertonic 3 (fallback)
   ↓
small multipart WAV chunks
   ↓
M5GO ring-buffer playback
```

発話入力は固定秒数ではなく、PTT `listen.end` または将来のVAD終端までを1 utteranceとして扱います。LLM回答全体の長さと、M5GOへ送る8〜18文字程度のTTSチャンク長は独立しています。

主なAPI:

```text
GET  /api/voice/status
GET  /api/voice/protocol
POST /api/voice/start|stop|restart
POST /v1/audio/transcriptions
POST /v1/audio/speech
POST /v1/audio/speech/stream
POST /v1/voice/chat
POST /v1/voice/chat/stream
```

`system / optional max_tokens / history / session_id / reset_session` の仕様は [`docs/VOICE_CONTEXT.md`](docs/VOICE_CONTEXT.md) を参照してください。

## ASR / TTS auto-unload

```text
ASR_AUTO_UNLOAD=0
ASR_IDLE_TIMEOUT_SECONDS=300
TTS_AUTO_UNLOAD=0
TTS_IDLE_TIMEOUT_SECONDS=300
```

ASRを有効にした場合はSenseVoice recognizer/ONNX sessionだけを解放し、TTSを有効にした場合はresident Piperとロード済みSupertonic sessionだけを解放します。voice worker自体は必要に応じて維持され、次回要求で対象モデルのみlazy loadします。

詳細: [`docs/RESIDENT_MODE.md`](docs/RESIDENT_MODE.md)

## 保存先

```text
/share/Public/Qwen3-0.6B-Q8_0.gguf
/share/Public/QnapAssistant/config.env
/share/Public/QnapAssistant/openrouter.key     # mode 0600, APIでは値を返さない
/share/Public/QnapAssistant/qnapassistant.pid
/share/Public/QnapAssistant/admin.log
/share/Public/QnapAssistant/llama-server.log
/share/Public/QnapAssistant/benchmark.txt
/share/Public/QnapAssistant/voice/
/share/Public/QnapAssistant/voice/sessions/
```

## Qwen3 Thinking

`THINKING_MODE` は **Local Qwenのみ** に適用します。

- `off`: Qwen3 thinkingを無効化
- `on`: thinkingを有効化
- `passthrough`: クライアント/モデル既定

OpenRouterへ `/think` / `/no_think` や llama.cpp固有 `chat_template_kwargs` は転送しません。OpenRouter reasoningはOpenRouter専用設定で制御します。

## Voice reply length

```text
VOICE_REPLY_MAX_TOKENS=0
```

`0` は `max_tokens` を送らず、選択したLLM backendの標準値に従います。1〜2048を明示した場合のみ回答全体の上限として使います。M5GO音声チャンク長とは無関係です。

## 管理UI / Debug API

ブラウザ: `http://<NAS-IP>:11435/`

```text
GET  /health
GET  /api/status
GET/PUT /api/config
GET/PUT /api/thinking
GET  /api/logs
GET  /api/models
POST /api/models/select
POST /api/models/download
GET/PUT/DELETE /api/openrouter/key
GET  /api/openrouter/models
POST /api/openrouter/test
POST /api/llm/start|stop|restart
GET  /api/voice/status
POST /api/voice/start|stop|restart
```

## TS-253Be 実機ベースライン

QNAP TS-253Be / Celeron J3455:

- Qwen3-0.6B Q8_0: 約610 MiB
- `llama-bench pp128`: 16.41 ± 1.67 tok/s
- `llama-bench tg64`: 7.75 ± 1.39 tok/s
- Piper Plus resident TTS: 実測 RTF 約0.23〜0.29
- SenseVoice / Piper / Qwen local経路は実機確認済み

OpenRouter追加機能は0.5で導入し、ネットワーク/API Key実機疎通はNAS上の `POST /api/openrouter/test` を使って確認します。

## 管理画面（ダッシュボード・診断）

管理画面（`http://<NAS-IP>:11435/`）はタブで分かれています：ダッシュボード／AIモデル／OpenRouter／音声／診断／更新。

- **ダッシュボード**：AIの状態（待機中・モデル読み込み中・入力を読み込み中 xx%・回答を生成中）、起動・再起動・停止、CPU使用率とメモリ（直近の推移）、入力の読み込み速度・生成速度（llama.cppのログから取得）、待ち行列、最近の処理（SelfCareなどの依頼の結果・所要時間・速度）。3秒ごとに更新します。
- **診断**：
  - セルフチェック：設定・CPU命令（AVXの有無）・モデルの量子化とCPUの相性・空きメモリ・空き容量・応答・最近の失敗を確認し、対処法を表示。
  - 診断レポート：CPU・メモリ・設定（APIキー等は伏せ字）・モデル一覧・処理履歴・ログ末尾をJSONでダウンロード／コピー。
  - 処理履歴（詳細）、ログ（行数・絞り込み・エラーのみ・自動更新）、ローカルAI入出力テスト。

API：`GET /api/monitor`（ダッシュボード用の集約値）、`GET /api/debug/selfcheck`、`GET /api/debug/report[?download=1]`。依頼の本文・回答・ジョブIDは含みません。処理履歴は直近30件をメモリに保持し、再起動で消えます。

同梱の llama.cpp は b12852（Gemma 4 対応）。変更履歴は `docs/CHANGELOG.md`。

## AVXなしCPU向けのllama.cpp改修（Q4_K / Q6_K）

TS-253Be（Celeron J3455）はAVXを持たないため、標準のllama.cppではQ4_K/Q6_K（Q4_K_Mモデルの主な形式）の内積計算が逐次処理（スカラー）になります。`scripts/llama-patches/0001-*.patch` で、既存のAVX実装を128ビットのSSE4.1/SSSE3命令だけで書き直した経路を追加しています（AVX命令は使いません）。

- 正しさ：llama.cppの `test-quantize-fns` をビルド時に実行し、参照実装との誤差が改修前と同一であることを確認。
- 速度（SSE4.2のみのビルド、開発環境のCPUで `test-quantize-perf` の内積）：Q4_K 19.5→8.9 cycles/32値（約2.2倍）、Q6_K 23.4→11.3（約2.1倍）。
- 実機での効果は `llama-bench` で確認してください（注意機構など他の処理もあるため、全体の速度向上はこれより小さくなります）。

## GitHub Actionsのコスト抑制

通常CIでは **llama.cppを毎回再ビルドしません**（`RUNTIME_CACHE_VERSION` を意図的に変えたときだけ、一度だけ自動で再ビルドします）。pinned runtimeをActions cacheから復元し、cache miss時のみ成功済みbaseline QPKG artifactを再利用します。それも無い場合は高コストな再ビルドを自動開始せずfail-fastします。sherpa-onnxもstatic dependencyをキャッシュします。

同じPRの古いrunは `concurrency` とActions APIでキャンセルし、docs/READMEだけの変更ではQPKG CIを起動しません。

## QNAPへのインストール

1. `Build QNAP QPKG` の成功Artifact `QnapAssistant-x86_64` を取得
2. QTS → App Center → 手動インストール
3. Qnap Assistantを有効化
4. `http://<NAS-IP>:11435/` を開く
5. Local利用ならQwen、OpenRouter利用ならAPI Key/モデルを設定
6. Voice Pipeline利用時はASR/TTS assetsを準備

モデルをauto-unloadしても、GGUF/音声モデルのファイル自体はディスクに残ります。
