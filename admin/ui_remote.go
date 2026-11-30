package main

import "strings"

// 管理画面の「リモート操作」カード（更新タブ）: ペアリング番号・ペア済みの機械・負荷記録のまとめ書き間隔。

const remoteCardHTML = `<div class="card" id="remoteCard"><h3>リモート操作（推論 PC）</h3>
<div class="upd-row"><label><input type="checkbox" id="remoteEnabled" onchange="remoteToggle()"> 遠隔の操作（PC からの更新・計測・同期）を有効にする</label><span id="remoteEnabledNote" class="hint"></span></div>
<div id="remoteBody"><div class="hint">LAN（10.x・172.16-31.x・192.168.x）の機械からだけ受け付けます。推論 PC（Noesis）から、更新・負荷の記録・データの取得を行うための鍵です。番号は 5 分だけ有効で、1 回使うと無効になります。</div>
<div class="upd-row"><button onclick="remotePairStart()">ペアリング番号を出す</button><span id="remoteCode" class="upd-version"></span><span id="remoteCodeNote" class="hint"></span></div>
<div id="remoteTokens" class="hint">読み込み中...</div>
<div class="upd-row"><label for="remoteFlush">負荷の記録のまとめ書き</label><select id="remoteFlush" onchange="remoteSaveFlush()"></select><span id="remoteFlushNote" class="hint"></span></div>
<div class="hint">1 分ごとの測定はメモリに積み、この間隔（または量の上限）でまとめてディスクへ書きます。間隔を長くするほど書き込みは減ります。</div>
</div></div>
`

const remoteScript = `<script>
window.remoteToggle=async function(){let c=el('remoteEnabled');if(!c.checked&&!confirm('遠隔の操作を無効にします。発行済みの鍵はすべて使えなくなります（有効に戻したらペアリングし直しです）。')){c.checked=true;return}try{await j('/api/remote/enabled',{method:'PUT',headers:{'Content-Type':'application/json'},body:JSON.stringify({enabled:c.checked})});remoteLoad()}catch(x){c.checked=!c.checked;el('remoteEnabledNote').textContent='失敗: '+x.message}};
window.remoteLoad=async function(){try{let en=await j('/api/remote/enabled');el('remoteEnabled').checked=en.enabled;el('remoteBody').style.display=en.enabled?'':'none';el('remoteEnabledNote').textContent=en.enabled?'':'無効です（新しい口はすべて閉じています）';if(!en.enabled)return;let d=await j('/api/remote/tokens');let e=el('remoteTokens');if(!d.tokens.length){e.textContent='ペアリングしている機械はありません。'}else{e.innerHTML='';d.tokens.forEach(t=>{let r=document.createElement('div');r.className='upd-row';let s=document.createElement('span');s.textContent=t.name+'（'+t.scopes.join('・')+'）'+(t.last_used?' 最終利用 '+new Date(t.last_used*1000).toLocaleString():' 未使用');let b=document.createElement('button');b.className='qa-danger';b.textContent='取り消す';b.onclick=()=>remoteRevoke(t.id,t.name);r.appendChild(s);r.appendChild(b);e.appendChild(r)})}
let sel=el('remoteFlush');if(!sel.options.length){d.flush_choices.forEach(m=>{let o=document.createElement('option');o.value=m;o.textContent=m>=60?(m/60)+' 時間ごと':m+' 分ごと';sel.appendChild(o)})}sel.value=String(d.load_settings.flush_minutes)}catch(x){el('remoteTokens').textContent='取得に失敗: '+x.message}};
window.remotePairStart=async function(){try{let d=await j('/api/remote/pair/start',{method:'POST',headers:{'Content-Type':'application/json'},body:'{}'});el('remoteCode').textContent=d.code;let end=d.expires_at*1000;let t=setInterval(()=>{let s=Math.round((end-Date.now())/1000);if(s<=0){clearInterval(t);el('remoteCode').textContent='';el('remoteCodeNote').textContent='番号の有効期限が切れました。';remoteLoad()}else{el('remoteCodeNote').textContent='推論 PC の Noesis で入力してください（残り '+s+' 秒）'}},1000)}catch(x){el('remoteCodeNote').textContent='失敗: '+x.message}};
window.remoteRevoke=async function(id,name){if(!confirm(name+' の鍵を取り消します。この機械からは操作できなくなります。'))return;try{await j('/api/remote/tokens/revoke',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({id:id})});remoteLoad()}catch(x){alert('失敗: '+x.message)}};
window.remoteSaveFlush=async function(){try{let d=await j('/api/remote/tokens');let s=d.load_settings;s.flush_minutes=Number(el('remoteFlush').value);await j('/api/remote/load/settings',{method:'PUT',headers:{'Content-Type':'application/json'},body:JSON.stringify(s)});el('remoteFlushNote').textContent='保存しました'}catch(x){el('remoteFlushNote').textContent='失敗: '+x.message}};
setTimeout(()=>remoteLoad(),900);
</script>`

func injectRemoteUI(html string) string {
	if strings.Contains(html, `id="remoteCard"`) {
		return html
	}
	// 更新のカードの直前へ入れる（シェルが見出しでタブへ振り分ける）。更新のカードが無ければ何もしない。
	anchor := `<div class="card" id="updateCard">`
	if !strings.Contains(html, anchor) {
		return html
	}
	html = strings.Replace(html, anchor, remoteCardHTML+anchor, 1)
	return strings.Replace(html, "</body>", remoteScript+"</body>", 1)
}
