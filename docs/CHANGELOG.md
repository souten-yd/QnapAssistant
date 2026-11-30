# 変更履歴

## 0.7.2 — 2026-11-30
- 自前の更新（画面・遠隔）: QTS の qpkg_cli は導入を裏で始めてすぐ戻ることがあるので、版が変わるまで最大 10 分待ってから照らす（以前は直後に照らして、実際は入っているのに「失敗」と記録していた）。

## 0.7.1 — 2026-11-30
- ベンチマークの翻訳: 翻訳専用のモデル（PLaMo Translate）には指示文を付けず本文だけを送り、訳す先を target_lang で渡す（0.7.0 では指示文まで訳されていた）。

## 0.7.0 — 2026-11-30

- 推論 PC からの遠隔の操作（LAN の中だけ・ペアリングの token が要る）: 更新（GitHub の Release だけ・SHA-256 を照らす）・負荷の記録（1 分ごと・まとめ書き・30 日）・データの書き出し。設定の「遠隔の操作」のスイッチで無効にできる。既存の口は変えていない。
- 内蔵 GPU（TS-253Be の Intel HD Graphics 500・Gen9）で llama.cpp を動かす **Vulkan 版 llama-server** を CPU 版と並べて同梱（`x86_64/bin/vulkan/`）。Mesa の ANV ドライバ・Vulkan ローダー・glibc を一式同梱し、同梱の ld.so 経由で起動するので QTS の glibc に依存しない。
- 設定 `LLM_DEVICE`（`auto` 既定 / `cpu` / `gpu`）と `GPU_LAYERS`（`all` 既定 / 数）を追加。`auto` は `/dev/dri/renderD*` と Vulkan の実デバイス（ソフトウェア描画の llvmpipe は除外）を確かめ、使えなければ・GPU 起動が途中で落ちれば CPU 版へ自動で戻る。`gpu` は GPU が使えなければ起動しない。
- 自己診断に「内蔵GPU（Vulkan）」を追加。llama-server のログ先頭に使ったデバイスを記録。
- ビルド：`scripts/build-llama-vulkan.sh`、Actions にキャッシュ付きの Vulkan バンドル工程と検証（AVX 命令なし・同梱ローダーで起動）を追加。
- **LAN からのベンチマーク**（`POST/GET/DELETE /api/remote/bench*`・token 不要・LAN の私的アドレスだけ・遠隔のスイッチで閉じる）: 短い質問・記事の要約・英→日の翻訳・話題の語を 1 つずつ流し、仕事ごとの秒・読み込みと生成の tok/s・トークン数・答え・メモリの最大・温度・使った端末（cpu/gpu）を記録（`bench-results.json`・最大 50 件）。流している間はほかの LLM の要求を待たせ、設定とモデルはメモリの上書きだけで変え（config.env は書かない）、終わったらもとへ戻す。モデルの遠隔取得（`/api/remote/models/download`・Hugging Face の https と SHA-256 必須）。
- llama.cpp の速さの設定を追加: `PROMPT_CACHE`・`CACHE_REUSE`・`CACHE_RAM`、Gemma 4 の MTP（`SPEC_DRAFT_MODEL`・`SPEC_DRAFT_N_MAX`。b12852 で使える）。既定は引数を足さない。
- Actions に Go の試験（`go vet`・`go test`）を追加。落ちたら QPKG を作らない。
- **この版は QNAP の実機で未測定**。速さと GPU の有無は実機で確認が必要（README「内蔵GPU」）。

## 0.6.0

- 同梱の llama.cpp を b6d05498（2026-08-18）から **b12852**（bb5aacd61）へ更新。Gemma 4（E2B・E4B）に対応。Qwen3 も引き続き対応。
- AVX 無し（TS-253Be / Celeron J3455）向けの `0001-x86-sse41-ssse3-q4_K-q6_K-vec-dot.patch`（Q4_K / Q6_K の SSE4.1/SSSE3 内積）は b12852 にそのまま当たる（上流に同等の改修は無く、外したパッチは無い）。
- ビルドに `-march=goldmont` を明示し、AVX 系の命令が出ないようにした。
- この PC での確認：ggml・llama のオブジェクトに ymm/zmm 命令が無いこと、`test-quantize-fns` 合格、Gemma 4 E2B Q4_0 の読み込みと生成が通ること。実機（QNAP）での速さは未測定。
- `RUNTIME_CACHE_VERSION` を `ts253be-sse42-static-v3-b12852` に上げ、一度だけ llama.cpp を再ビルドする。
