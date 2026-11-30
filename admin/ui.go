package main

const indexHTML = `<!doctype html><html lang="ja"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>QnapAssistant</title><style>
body{font-family:system-ui;margin:0;background:#101217;color:#eee}.wrap{max-width:1180px;margin:auto;padding:20px}.card{background:#191d25;border:1px solid #303745;border-radius:14px;padding:16px;margin:12px 0}input,select,button,textarea{background:#0f1218;color:#eee;border:1px solid #3b4454;border-radius:8px;padding:9px}input,select,textarea{width:100%;box-sizing:border-box}textarea{min-height:70px}button{cursor:pointer;margin:3px}.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(190px,1fr));gap:10px}.ok{color:#65d98b}.off{color:#e6bd5a}.bad{color:#f27a7a}pre{white-space:pre-wrap;max-height:380px;overflow:auto;background:#0c0e12;padding:12px;border-radius:8px}label{font-size:12px;color:#aeb7c6}.hint{font-size:12px;color:#8f9bad;margin:8px 0}.profile{border:1px solid #303745;border-radius:10px;padding:12px}.secret{font-family:monospace}h3{margin:2px 0 12px}</style></head><body><div class="wrap">
<h1>QnapAssistant</h1>
<div class="card"><h3>Runtime</h3><div><b>LLM:</b> <span id="status">...</span> <button onclick="act('start')">Load / Check</button><button onclick="act('stop')">Unload local</button><button onclick="act('restart')">Restart / Check</button></div><div><b>Voice:</b> <span id="voiceStatus">...</span> <button onclick="voiceAct('start')">Start worker</button><button onclick="voiceAct('stop')">Stop worker</button><button onclick="voiceAct('restart')">Restart worker</button></div></div>

<div class="card"><h3>Model residency / auto-unload</h3><div class="grid">
<div class="profile"><b>LLM (local Qwen)</b><label>Auto unload</label><select id="LLM_AUTO_UNLOAD"><option value="0">Disabled / resident</option><option value="1">Enabled</option></select><label>Idle seconds</label><input id="LLM_IDLE_TIMEOUT_SECONDS" type="number" min="1"><label>Model load timeout (seconds)</label><input id="LLM_LOAD_TIMEOUT_SECONDS" type="number" min="30" max="3600"><label>Generation timeout (seconds)</label><input id="LLM_GENERATE_TIMEOUT_SECONDS" type="number" min="30" max="3600"></div>
<div class="profile"><b>ASR (SenseVoice)</b><label>Auto unload</label><select id="ASR_AUTO_UNLOAD"><option value="0">Disabled / resident</option><option value="1">Enabled</option></select><label>Idle seconds</label><input id="ASR_IDLE_TIMEOUT_SECONDS" type="number" min="1"></div>
<div class="profile"><b>TTS (Piper / Supertonic)</b><label>Auto unload</label><select id="TTS_AUTO_UNLOAD"><option value="0">Disabled / resident</option><option value="1">Enabled</option></select><label>Idle seconds</label><input id="TTS_IDLE_TIMEOUT_SECONDS" type="number" min="1"></div>
</div><div class="hint">ASR/TTS auto-unload releases only that model/session. The voice worker stays lightweight and reloads the required model lazily.</div><button onclick="saveResidency()">Save residency</button></div>

<div class="card"><h3>LLM provider</h3><div class="grid"><div><label>Provider</label><select id="LLM_PROVIDER"><option value="local">Local Qwen / llama.cpp</option><option value="openrouter">OpenRouter</option></select></div></div><button onclick="saveProvider()">Apply provider</button><div class="hint">Switching provider unloads the local llama process. Voice sessions/history are provider-independent.</div></div>

<div class="card"><h3>OpenRouter</h3>
<div class="grid"><div><label>API key</label><input id="orKey" class="secret" type="password" autocomplete="new-password" placeholder="sk-or-... (never displayed after save)"></div><div><label>Key status</label><div id="orKeyStatus" class="hint">...</div></div></div><button onclick="saveORKey()">Save API key</button><button onclick="clearORKey()">Clear API key</button>
<div class="grid"><div><label>Base URL</label><input id="OPENROUTER_BASE_URL"></div><div><label>Primary model</label><input id="OPENROUTER_MODEL" placeholder="openrouter/free"></div><div><label>Fallback models (comma separated, ordered)</label><input id="OPENROUTER_FALLBACK_MODELS"></div><div><label>Preset</label><input id="OPENROUTER_PRESET"></div></div>
<div class="grid"><div><label>Model browser</label><select id="orModels"></select></div><div><label>List</label><select id="orFree"><option value="1">Free models only</option><option value="0">All models</option></select></div></div><button onclick="loadORModels()">Load model list</button><button onclick="useORModel()">Use selected as primary</button>
<div class="grid"><div><label>Temperature (blank=voice/default)</label><input id="OPENROUTER_TEMPERATURE"></div><div><label>Top P (blank=default)</label><input id="OPENROUTER_TOP_P"></div><div><label>Reasoning effort</label><select id="OPENROUTER_REASONING_EFFORT"><option value="">Model default</option><option value="none">none</option><option value="minimal">minimal</option><option value="low">low</option><option value="medium">medium</option><option value="high">high</option><option value="xhigh">xhigh</option><option value="max">max</option></select></div><div><label>Provider sort</label><select id="OPENROUTER_PROVIDER_SORT"><option value="">OpenRouter default</option><option value="price">price</option><option value="throughput">throughput</option><option value="latency">latency</option></select></div></div>
<div class="grid"><div><label>Allow provider fallbacks</label><select id="OPENROUTER_ALLOW_FALLBACKS"><option value="1">Yes</option><option value="0">No</option></select></div><div><label>Require parameter support</label><select id="OPENROUTER_REQUIRE_PARAMETERS"><option value="0">No</option><option value="1">Yes</option></select></div><div><label>Data collection</label><select id="OPENROUTER_DATA_COLLECTION"><option value="">Default</option><option value="deny">deny</option><option value="allow">allow</option></select></div><div><label>Zero data retention only</label><select id="OPENROUTER_ZDR"><option value="">Default</option><option value="1">Yes</option><option value="0">No</option></select></div></div>
<div class="grid"><div><label>Provider only (CSV)</label><input id="OPENROUTER_PROVIDER_ONLY"></div><div><label>Provider ignore (CSV)</label><input id="OPENROUTER_PROVIDER_IGNORE"></div><div><label>Max prompt price / 1M tokens</label><input id="OPENROUTER_MAX_PRICE_PROMPT"></div><div><label>Max completion price / 1M tokens</label><input id="OPENROUTER_MAX_PRICE_COMPLETION"></div><div><label>HTTP-Referer (optional)</label><input id="OPENROUTER_HTTP_REFERER"></div><div><label>X-Title</label><input id="OPENROUTER_X_TITLE"></div></div>
<button onclick="saveORSettings()">Save OpenRouter settings</button><button onclick="testOR()">Safe free test (8 tokens)</button><pre id="orTest"></pre><div class="hint">Safe test forces <code>openrouter/free</code> unless an API caller explicitly sets allow_paid=true. This web UI never enables paid test mode.</div></div>

<div class="card"><h3>Local GGUF models</h3><select id="models"></select><button id="selectLocalModel" onclick="selectModel()">Select local model</button><button onclick="refreshLocalModels().catch(()=>{})">一覧を更新</button><div id="modelSelectionState" role="status"></div>
<label for="dlpreset">ダウンロード候補</label><select id="dlpreset" onchange="applyLocalModelPreset()"><option value="">カスタムURL（手入力）</option>
<option value="Qwen3-4B-Instruct-2507-Q4_K_M" data-url="https://huggingface.co/unsloth/Qwen3-4B-Instruct-2507-GGUF/resolve/18727206c51467496bfba014368bd0a30e97f411/Qwen3-4B-Instruct-2507-Q4_K_M.gguf?download=true" data-filename="Qwen3-4B-Instruct-2507-Q4_K_M.gguf" data-sha256="3605803b982cb64aead44f6c1b2ae36e3acdb41d8e46c8a94c6533bc4c67e597">Qwen3-4B-Instruct-2507 · Q4_K_M · 約2.50 GB · 会話向け・非思考</option>
<option value="Qwen3-4B-Instruct-2507-Q4_0" data-url="https://huggingface.co/unsloth/Qwen3-4B-Instruct-2507-GGUF/resolve/a06e946bb6b655725eafa393f4a9745d460374c9/Qwen3-4B-Instruct-2507-Q4_0.gguf?download=true" data-filename="Qwen3-4B-Instruct-2507-Q4_0.gguf" data-sha256="e0ba675d86ab277c61701c6793659b2ae801d95e3be791464c321e6fbf613be2">Qwen3-4B-Instruct-2507 · Q4_0 · 約2.38 GB · AVXなしCPU（Celeron J3455等）向け・非思考</option>
<option value="Qwen3-1.7B-Q4_K_M" data-url="https://huggingface.co/unsloth/Qwen3-1.7B-GGUF/resolve/bd59ef4c1c7af8b7ade0d473f3ab0d48b9f1d338/Qwen3-1.7B-Q4_K_M.gguf?download=true" data-filename="Qwen3-1.7B-Q4_K_M.gguf" data-sha256="b139949c5bd74937ad8ed8c8cf3d9ffb1e99c866c823204dc42c0d91fa181897">Qwen3-1.7B · Q4_K_M · 約1.11 GB · 軽量</option>
<option value="Qwen3-8B-Q4_K_M" data-url="https://huggingface.co/Qwen/Qwen3-8B-GGUF/resolve/7c41481f57cb95916b40956ab2f0b139b296d974/Qwen3-8B-Q4_K_M.gguf?download=true" data-filename="Qwen3-8B-Q4_K_M.gguf" data-sha256="d98cdcbd03e17ce47681435b5150e34c1417f50b5c0019dd560e4882c5745785">Qwen3-8B · Q4_K_M · 約5.03 GB · SelfCare週次分析（16GB RAM / 16K設定候補）</option>
<option value="Qwen3-8B-Q5_K_M" data-url="https://huggingface.co/Qwen/Qwen3-8B-GGUF/resolve/7c41481f57cb95916b40956ab2f0b139b296d974/Qwen3-8B-Q5_K_M.gguf?download=true" data-filename="Qwen3-8B-Q5_K_M.gguf" data-sha256="068bae163faa96ad48032daf4e071a6a28fe67d8dcc95367609c2ff165e52738">Qwen3-8B · Q5_K_M · 約5.85 GB · SelfCare健康記録の日本語分析向け</option>
<option value="ornith-1.0-9b-Q4_K_M" data-url="https://huggingface.co/ornith-ai/Ornith-1.0-9B-GGUF/resolve/d6b5f9b2ef835df5085615e0c405ce0092cc8b53/ornith-1.0-9b-Q4_K_M.gguf?download=true" data-filename="ornith-1.0-9b-Q4_K_M.gguf" data-sha256="5720d1f671b4996481274fffe01868c3c36e87c135cc8538471cc7bd6087b106">Ornith 1.0 9B · Q4_K_M · 約5.63 GB</option></select>
<div class="hint">候補を選ぶとURL・ファイル名・SHA-256を入力します。Download to Publicでダウンロード後、上の一覧からSelect local modelで切り替えてください。4B Instructは非思考の会話向け、1.7Bは軽量モデルです。AVXのないCPU（TS-253BeのCeleron J3455など）では、Q4_0・Q4_K_Mが高速です（Q8_0・Q5系・IQ系は低速）。Ornithはコード生成向けの推論モデルです。SelfCareの1週間分を日次集計＋重要な測定点として分析する場合、16GB RAMのNASではQwen3-8B Q4_K_Mを選び、CONTEXT=16384を目標に設定してください（入力約6千〜1.2万トークン＋回答）。モデルの選択後、Local llama.cpp settingsでCONTEXTに16384を入力してSave local LLM settingsで保存し、Load / Checkで起動してください。現在のSelfCare AI相談はApple Healthの生データ全体を自動送信しません。16KのFP16 KVキャッシュだけで概算約2.25 GiBかかり、モデル約5.03GBとは別にOS・SelfCare・推論処理のRAMも必要です。搭載RAMが16GBでも空きRAMや他アプリの使用状況によっては起動できない場合があるため、実機で確認してください。既定のCONTEXT=4096や使用モデルは自動変更しません。NASでの速度・回答品質は未検証で、動作時はモデル容量以外のメモリも必要です。Qwen3 Thinking設定はOrnithには適用されません。</div><div class="grid"><div><label>Download URL</label><input id="dlurl"></div><div><label>Filename (.gguf)</label><input id="dlname"></div><div><label for="dlsha256">SHA-256（任意）</label><input id="dlsha256"></div></div><button id="downloadLocalModel" onclick="downloadModel()">Download to Public</button><progress id="dlprogress" max="100" value="0" hidden style="width:100%"></progress><div id="dlstate" role="status" aria-live="polite"></div></div>

<div class="card"><h3>Local llama.cpp settings</h3><div class="grid"><div><label>Qwen3 Thinking</label><select id="thinking"><option value="off">OFF - fast</option><option value="on">ON - think</option><option value="passthrough">Client / model default</option></select></div></div><button onclick="setThinking()">Apply Thinking Mode</button><div id="form" class="grid"></div><label>EXTRA_ARGS</label><input id="EXTRA_ARGS"><button onclick="saveLocalCfg()">Save local LLM settings</button></div>

<div class="card"><h3>ローカルAI 入出力テスト</h3>
<div class="hint">現在選択中のローカルGGUFへ手動で質問を送信し、生成された回答を確認します。SelfCareの要約JSONも貼り付け可能です。<b>OpenRouterには送信しません。</b> 入力・回答をこの機能で保存することはありません。</div>
<div id="aiTestTarget" class="hint" role="status">テスト対象: 使用中のローカルモデル（送信時に確認）</div>
<div class="profile" id="aiMemMonitor" style="margin:12px 0" aria-label="NAS空きメモリ推移">
<h4 style="margin:0 0 8px">RAM空き容量モニター（MemAvailable）</h4>
<div class="hint">推論テスト中は自動計測。手動で開始すれば、モデルのロード前から追跡できます。1秒間隔・直近5分の履歴です。</div>
<button id="aiMemStart" onclick="startAiMemWatch()">計測開始 / 履歴をリセット</button><button id="aiMemStop" onclick="stopAiMemWatch()" disabled>計測停止</button>
<div id="aiMemState" class="hint" role="status" aria-live="polite">停止中。開始ボタンまたは回答生成で計測します。</div>
<div class="grid" style="margin:8px 0"><div><b>現在の空き</b><div id="aiMemNow">—</div></div><div><b>計測中の最小空き</b><div id="aiMemLow">—</div></div><div><b>開始時との差</b><div id="aiMemDelta">—</div></div><div><b>総RAM / サンプル数</b><div id="aiMemTotal">—</div></div></div>
<svg id="aiMemChart" viewBox="0 0 600 130" preserveAspectRatio="none" style="display:block;width:100%;height:130px;background:#111722;border:1px solid #303745;border-radius:8px" role="img" aria-label="RAM空き容量の時系列グラフ。縦軸0から総メモリ、横軸は計測時刻">
<line x1="12" y1="12" x2="588" y2="12" stroke="#303745"/><line x1="12" y1="65" x2="588" y2="65" stroke="#303745"/><line x1="12" y1="118" x2="588" y2="118" stroke="#303745"/>
<polyline id="aiMemLine" points="" fill="none" stroke="#61b3ff" stroke-width="2.5" stroke-linejoin="round" stroke-linecap="round"/><circle id="aiMemDot" cx="-10" cy="-10" r="4" fill="#61b3ff"/></svg>
<div id="aiMemAxis" class="hint">横軸：経過時間（直近5分）／縦軸：0～総RAM（GiB）。グラフと最小値はブラウザ内だけに保持します。</div>
<div class="hint">LinuxのMemAvailableはキャッシュ回収分を含む利用可能RAMの推定値です。モデル単体の使用量ではありません。ブラウザがバックグラウンドにあるとサンプリングが遅れる場合があります。NASディスクへ履歴は保存しません。</div>
</div>
<label for="aiTestSystem">システム指示（任意）</label><textarea id="aiTestSystem" rows="3" maxlength="4000">あなたは健康記録の整理を支援します。実測値と推定値を区別し、無理な減量や病気の診断、薬の変更は勧めず、日本語で簡潔に回答してください。</textarea>
<label for="aiTestInput">入力（質問、測定記録、週次集約JSONなど）</label><textarea id="aiTestInput" rows="8" maxlength="60000" placeholder="例: この1週間の体重・血圧・睡眠・食事の記録から傾向と生活改善の候補を教えてください。"></textarea>
<div class="grid"><div><label for="aiTestMaxTokens">最大出力トークン数</label><select id="aiTestMaxTokens"><option value="256">256</option><option value="512" selected>512</option><option value="1024">1024</option><option value="2048">2048</option></select></div></div>
<button id="aiTestRun" onclick="runAiTest()">回答を生成</button><button id="aiTestCancel" onclick="cancelAiTest()" disabled>中止</button><button onclick="fillAiTestExample()">架空の7日データを入力</button>
<div id="aiTestState" class="hint" role="status" aria-live="polite"></div>
<label for="aiTestOutput">出力（AIの回答）</label><pre id="aiTestOutput" style="min-height:90px" aria-live="polite"></pre>
<div id="aiTestMeta" class="hint"></div>
<div class="hint">通信中は時間がかかる場合があります。中止するとブラウザからの処理をキャンセルします。16Kコンテキストでも入力のトークン数はモデルにより異なり、上限超過時はエラーになります。実際のSelfCare記録の自動取込・自動送信は行いません。</div></div>

<div class="card"><h3>Voice client profiles</h3><div class="grid"><div><label>Default profile</label><select id="VOICE_PROFILE_DEFAULT"><option value="generic">Generic</option><option value="m5go">M5GO</option></select></div></div><div class="grid"><div class="profile"><b>Generic</b><div class="grid"><div><label>Sample rate (0=native)</label><input id="VOICE_GENERIC_SAMPLE_RATE"></div><div><label>Peak target (0=off)</label><input id="VOICE_GENERIC_PEAK_TARGET"></div><div><label>Strip emoji</label><select id="VOICE_GENERIC_STRIP_EMOJI"><option value="0">No</option><option value="1">Yes</option></select></div><div><label>Stream format</label><select id="VOICE_GENERIC_STREAM_FORMAT"><option value="ndjson">NDJSON + base64</option><option value="multipart">Multipart binary</option></select></div><div><label>Chunk min chars</label><input id="VOICE_GENERIC_CHUNK_MIN_CHARS"></div><div><label>Chunk max chars</label><input id="VOICE_GENERIC_CHUNK_MAX_CHARS"></div></div></div><div class="profile"><b>M5GO</b><div class="grid"><div><label>Sample rate</label><input id="VOICE_M5_SAMPLE_RATE"></div><div><label>Peak target</label><input id="VOICE_M5_PEAK_TARGET"></div><div><label>Strip emoji</label><select id="VOICE_M5_STRIP_EMOJI"><option value="0">No</option><option value="1">Yes</option></select></div><div><label>Stream format</label><select id="VOICE_M5_STREAM_FORMAT"><option value="multipart">Multipart binary</option><option value="ndjson">NDJSON + base64</option></select></div><div><label>Chunk min chars</label><input id="VOICE_M5_CHUNK_MIN_CHARS"></div><div><label>Chunk max chars</label><input id="VOICE_M5_CHUNK_MAX_CHARS"></div></div></div></div><button onclick="saveVoiceProfiles()">Save voice profiles</button></div>

<div class="card"><h3>Voice response</h3><div class="grid"><div><label>Reply max tokens (0=backend default)</label><input id="VOICE_REPLY_MAX_TOKENS"></div><div><label>Temperature</label><input id="VOICE_REPLY_TEMPERATURE"></div></div><label>System prompt</label><textarea id="VOICE_SYSTEM_PROMPT"></textarea><button onclick="saveVoiceResponse()">Save voice response</button></div>
<div class="card"><h3>Logs</h3><button onclick="logs('llama')">llama-server</button><button onclick="logs('admin')">manager</button><pre id="logs"></pre></div>
</div><script>
const localKeys=['THREADS','THREADS_BATCH','CONTEXT','BATCH','UBATCH','PARALLEL','LLM_DEVICE','GPU_LAYERS','ADMIN_PORT','BACKEND_PORT'];
const residencyKeys=['LLM_AUTO_UNLOAD','LLM_IDLE_TIMEOUT_SECONDS','LLM_LOAD_TIMEOUT_SECONDS','LLM_GENERATE_TIMEOUT_SECONDS','ASR_AUTO_UNLOAD','ASR_IDLE_TIMEOUT_SECONDS','TTS_AUTO_UNLOAD','TTS_IDLE_TIMEOUT_SECONDS'];
const orKeys=['OPENROUTER_BASE_URL','OPENROUTER_MODEL','OPENROUTER_FALLBACK_MODELS','OPENROUTER_PRESET','OPENROUTER_TEMPERATURE','OPENROUTER_TOP_P','OPENROUTER_REASONING_EFFORT','OPENROUTER_PROVIDER_SORT','OPENROUTER_ALLOW_FALLBACKS','OPENROUTER_REQUIRE_PARAMETERS','OPENROUTER_DATA_COLLECTION','OPENROUTER_ZDR','OPENROUTER_PROVIDER_ONLY','OPENROUTER_PROVIDER_IGNORE','OPENROUTER_MAX_PRICE_PROMPT','OPENROUTER_MAX_PRICE_COMPLETION','OPENROUTER_HTTP_REFERER','OPENROUTER_X_TITLE'];
const voiceKeys=['VOICE_PROFILE_DEFAULT','VOICE_GENERIC_SAMPLE_RATE','VOICE_GENERIC_PEAK_TARGET','VOICE_GENERIC_STRIP_EMOJI','VOICE_GENERIC_STREAM_FORMAT','VOICE_GENERIC_CHUNK_MIN_CHARS','VOICE_GENERIC_CHUNK_MAX_CHARS','VOICE_M5_SAMPLE_RATE','VOICE_M5_PEAK_TARGET','VOICE_M5_STRIP_EMOJI','VOICE_M5_STREAM_FORMAT','VOICE_M5_CHUNK_MIN_CHARS','VOICE_M5_CHUNK_MAX_CHARS'];
const el=id=>document.getElementById(id);
async function j(u,o){let r=await fetch(u,o);if(!r.ok)throw new Error(await r.text());return r.json()}
function values(keys){let c={};for(let k of keys){let e=el(k);if(e)c[k]=e.value}return c}
async function putCfg(c){await j('/api/config',{method:'PUT',headers:{'Content-Type':'application/json'},body:JSON.stringify(c)});await refresh()}
async function refresh(){try{let s=await j('/api/status');let remote=s.llm_provider==='openrouter';el('status').textContent=(remote?('OpenRouter / '+(s.openrouter_model||'-')+' / key '+(s.openrouter_key_configured?'set':'missing')):('Local / '+(s.llm_loaded?'loaded':'unloaded')))+' | RAM free '+Math.round((s.memory_available_bytes||0)/1048576)+' MB | load '+(s.load1||'-');el('status').className=s.llm_ready?'ok':'off';let v=await j('/api/voice/status');if(v.worker_running){el('voiceStatus').textContent='worker up | ASR '+(v.asr_loaded?'hot':'cold')+(v.asr_auto_unload?' / auto':'')+' | Piper '+(v.piper_resident?'hot':'cold')+(v.tts_auto_unload?' / auto':'')+' | Supertonic '+(v.tts_loaded?'hot':'lazy');el('voiceStatus').className='ok'}else{el('voiceStatus').textContent='worker stopped / models cold';el('voiceStatus').className='off'}let c=await j('/api/config');el('LLM_PROVIDER').value=c.LLM_PROVIDER||'local';for(let k of localKeys.concat(residencyKeys,orKeys,voiceKeys,['VOICE_REPLY_MAX_TOKENS','VOICE_REPLY_TEMPERATURE','VOICE_SYSTEM_PROMPT'])){let e=el(k);if(e)e.value=c[k]??''}el('EXTRA_ARGS').value=c.EXTRA_ARGS||'';let th=await j('/api/thinking');el('thinking').value=th.mode||'off';let key=await j('/api/openrouter/key');el('orKeyStatus').textContent=key.configured?('configured / fingerprint '+key.fingerprint):'not configured';}catch(e){el('status').textContent=e.message;el('status').className='bad'}}
async function act(x){await j('/api/llm/'+x,{method:'POST'});refresh()}
async function voiceAct(x){await j('/api/voice/'+x,{method:'POST'});refresh()}
async function saveResidency(){await putCfg(values(residencyKeys))}
async function saveProvider(){await putCfg({LLM_PROVIDER:el('LLM_PROVIDER').value})}
async function saveORKey(){if(!el('orKey').value){alert('API key is empty');return}await j('/api/openrouter/key',{method:'PUT',headers:{'Content-Type':'application/json'},body:JSON.stringify({api_key:el('orKey').value})});el('orKey').value='';refresh()}
async function clearORKey(){await j('/api/openrouter/key',{method:'DELETE'});el('orKey').value='';refresh()}
async function loadORModels(){el('orModels').innerHTML='<option>loading...</option>';try{let d=await j('/api/openrouter/models?free='+el('orFree').value);el('orModels').innerHTML=d.models.map(m=>'<option value="'+m.id+'">'+(m.free?'[FREE] ':'')+m.name+' — '+m.id+' / ctx '+(m.context_length||'?')+'</option>').join('')}catch(e){el('orModels').innerHTML='<option>'+e.message+'</option>'}}
function useORModel(){if(el('orModels').value)el('OPENROUTER_MODEL').value=el('orModels').value}
async function saveORSettings(){await putCfg(values(orKeys))}
async function testOR(){el('orTest').textContent='testing free route...';try{let d=await j('/api/openrouter/test',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({max_tokens:8})});el('orTest').textContent=JSON.stringify(d,null,2)}catch(e){el('orTest').textContent=e.message}}
async function setThinking(){await j('/api/thinking',{method:'PUT',headers:{'Content-Type':'application/json'},body:JSON.stringify({mode:el('thinking').value})});refresh()}
async function saveLocalCfg(){let c=values(localKeys);c.EXTRA_ARGS=el('EXTRA_ARGS').value;await putCfg(c)}
let aiMemTimer=null,aiMemPending=false,aiMemSamples=[],aiMemFirst=null,aiMemLatest=null,aiMemMin=null,aiMemCount=0,aiMemSession=0,aiMemError='';
function aiMemGiB(bytes){return (bytes/1073741824).toFixed(2)+' GiB';}
function aiMemRender(){
  if(!aiMemLatest)return;
  let last=aiMemLatest,initial=aiMemFirst;
  el('aiMemNow').textContent=aiMemGiB(last.available)+' ('+(100*last.available/last.total).toFixed(1)+'%)';
  el('aiMemLow').textContent=aiMemGiB(aiMemMin);
  let change=last.available-initial.available;
  el('aiMemDelta').textContent=(change>0?'+':'')+(change/1073741824).toFixed(2)+' GiB';
  el('aiMemTotal').textContent=aiMemGiB(last.total)+' / '+aiMemCount+' 点';
  let oldest=aiMemSamples[0].at,range=Math.max(1000,last.at-oldest);
  let xy=aiMemSamples.map(s=>{let x=12+576*(s.at-oldest)/range,y=118-106*Math.min(1,Math.max(0,s.available/s.total));return [x,y]});
  el('aiMemLine').setAttribute('points',xy.map(p=>p[0].toFixed(1)+','+p[1].toFixed(1)).join(' '));
  let p=xy[xy.length-1];el('aiMemDot').setAttribute('cx',p[0].toFixed(1));el('aiMemDot').setAttribute('cy',p[1].toFixed(1));
  el('aiMemAxis').textContent='横軸：直近 '+Math.round((last.at-oldest)/1000)+'秒 / 縦軸：0 ～ '+aiMemGiB(last.total)+'（空きRAM）/ 最小値は計測開始以降';
}
function aiMemRecord(d,session){
  if(session!==aiMemSession)return false;
  let total=Number(d.total_bytes),available=Number(d.available_bytes),at=Number(d.sampled_at_unix_ms);
  if(!Number.isFinite(total)||total<=0||!Number.isFinite(available)||available<0||available>total||!Number.isFinite(at)||at<=0){aiMemError='取得データが不正です';return false;}
  let s={total,available,at};if(aiMemLatest&&s.at<=aiMemLatest.at)s.at=aiMemLatest.at+1;
  if(!aiMemFirst)aiMemFirst=s;
  aiMemLatest=s;aiMemMin=aiMemMin===null?available:Math.min(aiMemMin,available);
  aiMemCount++;aiMemSamples.push(s);
  while(aiMemSamples.length>300||aiMemSamples.length>1&&s.at-aiMemSamples[0].at>300000)aiMemSamples.shift();
  aiMemError='';aiMemRender();return true;
}
async function pollAiMemWatch(){
  if(aiMemPending)return;
  let session=aiMemSession;aiMemPending=true;
  try{let d=await j('/api/system/memory');if(aiMemRecord(d,session)&&session===aiMemSession){el('aiMemState').textContent=(aiMemTimer?'計測中（1秒間隔）':'計測終了')+' · '+new Date(aiMemLatest.at).toLocaleTimeString('ja-JP');}}
  catch(e){if(session===aiMemSession){aiMemError=e.message;el('aiMemState').textContent='空きRAM取得失敗: '+aiMemError;}}
  finally{aiMemPending=false;}
}
function startAiMemWatch(){
  if(aiMemTimer!==null)clearInterval(aiMemTimer);
  aiMemSession++;aiMemSamples=[];aiMemFirst=null;aiMemLatest=null;aiMemMin=null;aiMemCount=0;aiMemError='';
  el('aiMemNow').textContent='計測開始中…';el('aiMemLow').textContent='—';el('aiMemDelta').textContent='—';el('aiMemTotal').textContent='—';
  el('aiMemLine').setAttribute('points','');el('aiMemDot').setAttribute('cx','-10');el('aiMemDot').setAttribute('cy','-10');
  el('aiMemAxis').textContent='横軸：直近5分 / 縦軸：0 ～ 総RAM';
  el('aiMemState').textContent='空きRAMを計測しています…';
  el('aiMemStart').disabled=true;el('aiMemStop').disabled=false;
  aiMemTimer=setInterval(pollAiMemWatch,1000);pollAiMemWatch();
}
function stopAiMemWatch(){
  if(aiMemTimer===null)return;
  clearInterval(aiMemTimer);aiMemTimer=null;
  el('aiMemStart').disabled=false;el('aiMemStop').disabled=true;
  el('aiMemState').textContent='計測終了 · '+aiMemCount+'サンプル（この画面内に履歴を保持）'+(aiMemError?' / 最後の取得失敗: '+aiMemError:'');
}
let aiTestBusy=false,aiTestAbort=null;
function fillAiTestExample(){let days=[['Day1',74.8,127,82,6800,6.8,1800],['Day2',74.6,125,80,7200,7.0,1750],['Day3',74.5,128,83,6000,6.4,1900],['Day4',74.7,126,81,7500,7.3,1850],['Day5',74.5,124,79,8000,7.2,1780],['Day6',74.4,129,84,5000,6.7,1950],['Day7',74.3,125,80,8500,7.5,1800]];el('aiTestInput').value='以下は実在の人の記録ではない架空のテストデータです。7日間の傾向と生活改善の候補を教えてください。\n'+JSON.stringify({sample:'synthetic_only',days:days.map(d=>({day:d[0],weight_kg:d[1],systolic_mmHg:d[2],diastolic_mmHg:d[3],steps:d[4],sleep_hours:d[5],energy_intake_kcal:d[6]}))},null,2);el('aiTestState').textContent='架空の7日データを入力しました。実際の記録ではありません。';}
function cancelAiTest(){if(aiTestAbort)aiTestAbort.abort();}
// Runs through the asynchronous job API: the browser polls short requests, so a slow NAS CPU is not cut
// off by browser/reverse-proxy HTTP timeouts (e.g. 300 s). Cancel deletes the job on the server too.
let aiTestJob=null;
function aiTestSleep(ms){return new Promise(r=>setTimeout(r,ms))}
function aiTestAborted(){return aiTestAbort&&aiTestAbort.signal.aborted}
async function aiTestCancelJob(){if(!aiTestJob)return;let id=aiTestJob;aiTestJob=null;try{await fetch('/api/llm/jobs/'+id,{method:'DELETE'})}catch(e){}}
async function runAiTest(){if(aiTestBusy)return;let prompt=el('aiTestInput').value.trim();if(!prompt){el('aiTestState').textContent='入力欄に質問やデータを入力してください。';return;}let maxTokens=Number(el('aiTestMaxTokens').value);if(![256,512,1024,2048].includes(maxTokens)){el('aiTestState').textContent='最大出力トークン数の設定が不正です。';return;}let aiTestStartedMemWatch=aiMemTimer===null;if(aiTestStartedMemWatch)startAiMemWatch();aiTestBusy=true;aiTestAbort=new AbortController();el('aiTestRun').disabled=true;el('aiTestCancel').disabled=false;el('aiTestOutput').textContent='';el('aiTestMeta').textContent='';el('aiTestState').textContent='モデルと接続先を確認しています…';let started=Date.now();
 const stages={queued:'順番待ち',loading_model:'モデルを読み込み中',ready:'準備完了',generating:'入力の読み込み・回答の生成中'};
 try{let s=await j('/api/status');if(s.llm_provider!=='local'){el('aiTestTarget').textContent='OpenRouter選択中（送信しません）';throw new Error('ローカルLLMを選択してください。テスト用の健康データはOpenRouterへ送信しません。');}
  let cfg=await j('/api/config');el('aiTestTarget').textContent='Local / '+(s.model_path||'-')+' / CONTEXT '+(cfg.CONTEXT||'?')+' / 空きRAM '+Math.round((s.memory_available_bytes||0)/1048576)+' MiB';
  if(aiTestAborted())throw Object.assign(new Error('cancelled'),{name:'AbortError'});
  let messages=[];let system=el('aiTestSystem').value;if(system.trim())messages.push({role:'system',content:system});messages.push({role:'user',content:prompt});
  let created=await fetch('/api/llm/jobs',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({messages,max_tokens:maxTokens,temperature:0.2}),signal:aiTestAbort.signal});
  let createdRaw=await created.text();if(!created.ok)throw new Error('HTTP '+created.status+': '+createdRaw.slice(0,500));
  aiTestJob=JSON.parse(createdRaw).request_id;if(!aiTestJob)throw new Error('受付IDが返りませんでした。');
  let st={};
  for(;;){
   if(aiTestAborted())throw Object.assign(new Error('cancelled'),{name:'AbortError'});
   let r=await fetch('/api/llm/jobs/'+aiTestJob,{cache:'no-store',signal:aiTestAbort.signal});let raw=await r.text();
   if(!r.ok)throw new Error('HTTP '+r.status+': '+raw.slice(0,300));
   st=JSON.parse(raw);
   if(st.status==='completed')break;
   if(['failed','timed_out','cancelled'].includes(st.status))throw new Error((st.status==='timed_out'?'時間切れ':'失敗')+'（'+(st.error_code||st.status)+'）'+(st.error?': '+st.error:''));
   el('aiTestState').textContent=(stages[st.status]||st.status)+'… 経過 '+Math.round((Date.now()-started)/1000)+'秒（進み具合はダッシュボードで確認できます）';
   await aiTestSleep(2000);
  }
  let res=await fetch('/api/llm/jobs/'+aiTestJob+'/result',{cache:'no-store',signal:aiTestAbort.signal});let raw=await res.text();aiTestJob=null;
  if(!res.ok)throw new Error('HTTP '+res.status+': '+raw.slice(0,500));
  let data=JSON.parse(raw),choice=(data.choices||[])[0]||{},msg=choice.message||{};let content=typeof msg.content==='string'?msg.content:(Array.isArray(msg.content)?msg.content.filter(p=>p&&typeof p.text==='string').map(p=>p.text).join('\n'):'');if(!content.trim())throw new Error('AIから回答テキストが返りませんでした。');el('aiTestOutput').textContent=content;let use=data.usage||{},sec=((Date.now()-started)/1000).toFixed(1);el('aiTestMeta').textContent='処理時間 '+sec+'秒 / 入力 '+(use.prompt_tokens??'不明')+' tokens / 出力 '+(use.completion_tokens??'不明')+' tokens / 終了理由 '+(choice.finish_reason||'不明');el('aiTestState').textContent='完了しました。';
 }catch(e){const aborted=e.name==='AbortError'||aiTestAborted();if(aborted)await aiTestCancelJob();aiTestJob=null;el('aiTestState').textContent=aborted?'テストを中止しました。':'テスト失敗: '+e.message;}finally{if(aiTestStartedMemWatch){await pollAiMemWatch();stopAiMemWatch();}aiTestBusy=false;aiTestAbort=null;el('aiTestRun').disabled=false;el('aiTestCancel').disabled=true;}}
async function saveVoiceProfiles(){await putCfg(values(voiceKeys))}
async function saveVoiceResponse(){await putCfg(values(['VOICE_REPLY_MAX_TOKENS','VOICE_REPLY_TEMPERATURE','VOICE_SYSTEM_PROMPT']))}
async function selectModel(){let path=el('models').value;if(!path)return;try{await j('/api/models/select',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({path})});el('modelSelectionState').textContent='使用モデルを変更しました。Load / Checkで読み込めます。';await refreshLocalModels(path);refresh()}catch(e){el('modelSelectionState').textContent='モデル選択に失敗: '+e.message}}
function applyLocalModelPreset(){let p=el('dlpreset').selectedOptions[0];el('dlurl').value=p.dataset.url||'';el('dlname').value=p.dataset.filename||'';el('dlsha256').value=p.dataset.sha256||'';}
let localDownloadSubmitting=false,localDownloadError='',lastCompletedDownload='';
async function downloadModel(){if(localDownloadSubmitting)return;localDownloadSubmitting=true;localDownloadError='';el('downloadLocalModel').disabled=true;el('dlstate').textContent='ダウンロードを開始しています…';try{await j('/api/models/download',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({URL:el('dlurl').value.trim(),Filename:el('dlname').value.trim(),SHA256:el('dlsha256').value.trim()})})}catch(e){localDownloadError='ダウンロード開始に失敗: '+e.message;el('dlstate').textContent=localDownloadError}finally{localDownloadSubmitting=false;await refreshLocalDownload()}}
async function refreshLocalModels(preferred){try{let s=el('models'),previous=preferred||s.value;let ms=await j('/api/models');s.replaceChildren();for(let m of ms){let o=document.createElement('option');o.value=m.path;o.textContent=m.name+' ('+(m.size/1048576).toFixed(0)+' MiB)'+(m.selected?' · 使用中':'');s.appendChild(o)}let target=ms.find(m=>m.path===previous)||ms.find(m=>m.selected)||ms[0];if(target)s.value=target.path;el('selectLocalModel').disabled=!ms.length;if(!ms.length){let o=document.createElement('option');o.textContent='ダウンロード済みモデルなし';o.value='';s.appendChild(o)}}catch(e){el('modelSelectionState').textContent='モデル一覧の取得に失敗: '+e.message;throw e}}
function modelBytes(n){return (Math.max(0,n||0)/1048576).toFixed(1)+' MiB'}
async function refreshLocalDownload(){try{let d=await j('/api/models/download');el('downloadLocalModel').disabled=localDownloadSubmitting||d.active;let p=el('dlprogress');p.hidden=!d.active&&d.status!=='complete';if(d.total_bytes>0){p.value=Math.min(100,100*(d.written_bytes||0)/d.total_bytes)}else{p.removeAttribute('value')}let label={idle:'ダウンロード待機中',connecting:'接続中',downloading:'ダウンロード中',verifying:'検証中',complete:'完了',failed:'失敗'}[d.status]||'待機中';let info=label+(d.name?' · '+d.name:'');if(d.written_bytes||d.active){info+=' · '+modelBytes(d.written_bytes);if(d.total_bytes>0)info+=' / '+modelBytes(d.total_bytes)+' ('+p.value.toFixed(1)+'%)';if(d.active&&d.bytes_per_second>0)info+=' · '+modelBytes(d.bytes_per_second)+'/秒'}if(d.error)info+=' · '+d.error;if(d.status==='complete')info+=' · 一覧から選択して使用できます';el('dlstate').textContent=localDownloadError||info;let key=d.path+'|'+d.finished_at;if(d.status==='complete'&&!d.active&&key!==lastCompletedDownload){await refreshLocalModels(d.path);lastCompletedDownload=key}}catch(e){el('dlstate').textContent=localDownloadError||('ダウンロード状態の取得に失敗: '+e.message);el('downloadLocalModel').disabled=localDownloadSubmitting}}
async function pollLocalDownload(){await refreshLocalDownload();setTimeout(pollLocalDownload,1000)}
refreshLocalModels().catch(()=>{});pollLocalDownload();
async function logs(t){let r=await fetch('/api/logs?target='+t+'&lines=400');el('logs').textContent=await r.text()}
el('form').innerHTML=localKeys.map(k=>k==='LLM_DEVICE'?'<div><label>LLM_DEVICE (auto / cpu / gpu)</label><select id="LLM_DEVICE"><option value="auto">auto</option><option value="cpu">cpu</option><option value="gpu">gpu</option></select></div>':'<div><label>'+k+(k==='GPU_LAYERS'?' (all or number)':'')+'</label><input id="'+k+'"></div>').join('');refresh();setInterval(refresh,5000);
</script></body></html>`
