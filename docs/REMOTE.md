# 遠隔の操作（推論 PC から更新・負荷・データ）

決まり: 今ある口は変えない。**更新・負荷・書き出し（`/api/remote/update|load|export`）は token 必須**。**ベンチマークとモデルの取得（`/api/remote/bench*`・`/api/remote/models*`）は token 不要**（利用者の決定 2026-11-30。LAN の私的アドレスだけ・無効のスイッチで閉じる・仕事の上限・SHA-256 必須で守る）。

## LAN だけ・無効にするスイッチ
- `/api/remote/*` は **TCP の相手が LAN の私的アドレス（10/8・172.16/12・192.168/16）か loopback のときだけ**受け付ける（X-Forwarded-For は見ない）。Tailscale（100.64/10）・公開アドレス・IPv6 の公開/ULA は token があっても 403。
- 管理画面（更新タブ）の「遠隔の操作を有効にする」スイッチ。無効にすると新しい口は全部 403（`remote operations are disabled`）、発行済みの token は削除、状態は `remote.json` に残り再起動後も保つ。有効に戻したらペアリングし直し。既定は有効。`GET /api/remote/enabled`（LAN のみ・認証なし）で状態だけ読める。
- 既存の口（認証なし）は変更なし。

## 鍵
1. 管理画面（更新タブ）の「ペアリング番号を出す」で 6 桁の番号（5 分有効・1 回で無効・5 回違えたら無効）。
2. PC から `POST /api/remote/pair {"code","name","scopes":["read","update"]}` → `{"token"}`（本体はここで 1 回だけ）。
3. 保存は sha256 のハッシュだけ（`/share/Public/QnapAssistant/remote.json`・0600）。画面から取り消せる。1 分 30 回失敗で 429。
4. 以降は `Authorization: Bearer qa_...`。scope は read（状態・負荷・書き出し）と update（更新の実行）。

## 口
| 口 | scope | 内容 |
|---|---|---|
| GET /api/remote/update[?check=1] | read | 今の版・前の版・進み具合・（check=1 で）最新の版 |
| POST /api/remote/update | update | 更新。`X-Qnap-Update-Confirm: install` が要る。`{"version":"x.y.z"}` で版を指定（戻しも可） |
| GET /api/remote/load?since=&limit= | read | 負荷の点の差分（古い順） |
| GET /api/remote/export | read | 設定（鍵の類を除く）・モデル一覧・処理の履歴の要約・記録の状態 |

更新は GitHub の souten-yd/QnapAssistant の Release だけ（URL は受けない）。.qpkg と .sha256 を取り、SHA-256 が合わなければ入れない。導入は `qpkg_cli -m`（画面の更新と同じ `update-self.sh`）。

## 負荷の記録
1 分ごとに /proc・/sys を読むだけ（約 0.1ms）。メモリに積み、**まとめ書き**（選択制 15/30/60/180/360 分・既定 60 分。メモリが約 256KB に達したら前倒し・停止時に書く）。
日ごとの追記ファイル `/share/Public/QnapAssistant/load/load-YYYYMMDD.jsonl`。保持は 30 日・32MB（古い日のファイルごと削除）。
点の列名は Noesis の loadlog と同じ（cpu_proc・cpu_mach・rss・mem_*・io_*・disk_*・queue・self_ms・extra）。extra に llama（model・active・queued・done・pp_tps・gen_tps・wait_s）と temp_c。

## ベンチマーク（v0.7.0・token 不要・LAN だけ）
LAN の PC から、QNAP で llama.cpp の速さを測る。流している間、ほかの LLM の要求（`/v1/*`・音声・ジョブ）は**待たされる**（進行中の要求が終わるのを待ってから始める）。設定とモデルは**メモリの上書きだけ**で変え、`config.env` には書かない（途中で落ちても再起動で保存済みの設定に戻る）。終わったら（失敗・取り消しでも）もとのモデルと設定で立て直す（`restored`）。同時に 1 つだけ（2 つ目は 409）。`LLM_PROVIDER=local` のときだけ。

| 口 | 内容 |
|---|---|
| POST /api/remote/bench | 開始（202 `{id,total}`）。本文は下 |
| GET /api/remote/bench[?limit=] | 記録の一覧（新しい順・最大 50 件）と、流している最中のもの（`running`） |
| GET /api/remote/bench/{id} | 進み具合と結果 |
| DELETE /api/remote/bench/{id} | 取り消し（もとに戻してから終わる） |
| GET /api/remote/models | MODEL_DIR の .gguf の一覧（パス・大きさ・使用中） |
| POST /api/remote/models/download | `{"url","filename","sha256"}`。**https://huggingface.co/ だけ・sha256 必須**・.gguf を MODEL_DIR 直下へ・同時 1 件（ベンチマーク中は 409） |
| GET /api/remote/models/download | 取得の進み具合 |

```json
{"label":"gemma4 e2b cpu","model":"/share/Public/gemma-4-E2B-it-Q4_K_M.gguf",
 "settings":{"threads":4,"threads_batch":4,"context":4096,"batch":256,"ubatch":128,"prompt_cache":true,"cache_reuse":256,
             "device":"auto","gpu_layers":"all","thinking":false,"spec_draft_model":"mtp-gemma-4-E2B-it.gguf","spec_draft_n_max":4},
 "tasks":[{"kind":"short"},{"kind":"summary","id":"a1","title":"…","text":"…"},{"kind":"translate","text":"…"},{"kind":"keywords","text":"…"}]}
```
- `settings` は省いた項目を保存済みの設定のまま使う。`thinking:false`（既定）は `chat_template_kwargs.enable_thinking=false`・`reasoning_format=none` を送り、思考を切る（Gemma 4 は既定で思考が入る）。temperature は 0。
- `tasks` は最大 24 件・1 件の本文 8000 字・合計 60000 字・`max_tokens` 既定 256（上限 1024）。種類は `short`（短い質問。本文なら既定の問い）・`summary`（日本語で 3 文以内の要約）・`translate`（英→日の翻訳）・`keywords`（話題の語 5 つ）。記事は呼び手が渡す（QNAP は記事を保存しない。記録には答え 2000 字までと、見出し・長さだけを残す）。
- 結果（仕事ごと）: `seconds`（壁の秒）・`prompt_tps`・`gen_tps`・`prompt_tokens`・`gen_tokens`・`cached_tokens`・`answer`・`server_rss_peak_bytes`（llama-server の VmHWM）・`mem_available_min_bytes`・`temp_max_c`。全体: `device`（実際に使った端末 cpu/gpu）・`device_note`・`effective`（使った設定）・`load_seconds`（読み込み）・`summary`・`restored`。
- 記録は `/share/Public/QnapAssistant/bench-results.json`（終わったときに 1 度だけ書く・最大 50 件）。

## llama.cpp の速さの設定（config.env・画面の設定でも変えられる）
`PROMPT_CACHE`（`0` で `--no-cache-prompt`）・`CACHE_REUSE`（N>0 で `--cache-reuse N`）・`CACHE_RAM`（MiB。空は llama.cpp の既定）・`THREADS`・`THREADS_BATCH`・`CONTEXT`・`BATCH`・`UBATCH`。
**Gemma 4 の MTP（先読み）は b12852 で使える**: `SPEC_DRAFT_MODEL=<MODEL_DIR 直下の mtp-….gguf>`（`--spec-draft-model <path> --spec-type draft-mtp`）と `SPEC_DRAFT_N_MAX`（1〜16・0 は既定）。gemma4 は本体の KV を共有する経路（common/speculative.cpp の `is_mem_shared`）。効くかは実機で測る（CPU・内蔵 GPU とも未測定）。
