# 遠隔の操作（推論 PC から更新・負荷・データ）

決まり: 今ある口は変えない。**新しく足した `/api/remote/*`（pair・tokens・load/settings 以外）は token 必須**。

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
