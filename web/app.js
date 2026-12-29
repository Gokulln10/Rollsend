'use strict';
const el = id => document.getElementById(id);
const choose = el('choose'), files = el('files'), start = el('start');
const token = location.hash.slice(1);
// A new QR code can open in the same tab with only the fragment changed.
window.addEventListener('hashchange', () => location.reload());
const phoneZone = Intl.DateTimeFormat().resolvedOptions().timeZone;
const chunkSize = 4 * 1024 * 1024;
let queue = [], running = false, paused = false, saved = 0, skipped = 0, failures = [];
let destination = '';
const size = n => n >= 1e9 ? (n / 1e9).toFixed(2)+' GB' : (n / 1e6).toFixed(1)+' MB';
const prepared = new WeakMap();
const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));

async function post(path, body, transfer) {
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), 180000);
  try {
    const headers = {Authorization:'Bearer '+token,'X-Rollsend-Destination':destination};
    if (transfer) headers['X-Rollsend-Transfer'] = transfer;
    const res = await fetch('/api/'+path, {method:'POST', headers, body, signal:controller.signal});
    if (!res.ok) throw Object.assign(new Error(await res.text()), {code:res.status});
    return res.status === 204 ? null : await res.json();
  } finally { clearTimeout(timeout); }
}

async function pair() {
  try {
    if (!token) throw new Error();
    destination = await post('pair');
    el('connection').textContent = '● Paired';
    choose.disabled = false;
  } catch {
    el('connection').textContent = 'Offline';
    el('notice').textContent = 'Scan the QR code shown on your PC to connect.';
  }
}
function counts() {
  el('counts').textContent = saved+' saved · '+skipped+' skipped · '+failures.length+' failed';
}
files.onchange = () => {
  if (!files.files.length) return;
  queue = Array.from(files.files);
  failures = [];
  saved = skipped = 0;
  el('list').replaceChildren();
  el('errors').hidden = true;
  el('notice').textContent = '';
  el('last').textContent = '';
  el('paths').replaceChildren();
  el('locations').hidden = true;
  el('summary').textContent = queue.length+' selected';
  el('detail').textContent = size(queue.reduce((n,f)=>n+f.size,0));
  el('transfer').hidden = false;
  el('bar').value = 0;
  el('bar').hidden = false;
  counts();
  choose.className = 'secondary';
  choose.textContent = 'Change selection';
  start.hidden = false;
  start.textContent = 'Start transfer';
};
choose.onclick = () => {
  files.value = '';
  files.click();
};

// Sending an ArrayBuffer avoids a second, browser-managed file read during
// fetch. Never send or hash a short read from the phone's media provider.
async function readPiece(file,pos) {
  const end = Math.min(pos+chunkSize,file.size);
  for (let attempt=0; attempt<3; attempt++) {
    try {
      const buffer = await file.slice(pos,end).arrayBuffer();
      if (buffer.byteLength === end-pos) return buffer;
    } catch {
      // A file backed by a phone media provider may be temporarily unavailable.
    }
    if (attempt<2) await sleep(500*(attempt+1));
  }
  throw new Error('Cannot read this file on the phone. Make sure the original is downloaded, then select it again.');
}

function recordLocation(result) {
  const text = (result.Status==='duplicate' ? 'Already on PC' : 'Saved on PC')+' · '+result.Name;
  el('last').textContent = text;
  const entry = document.createElement('li');
  entry.textContent = text;
  el('paths').append(entry);
  el('locations').hidden = el('paths').childElementCount < 2;
}

async function send(file) {
  const bar = el('bar');
  const detail = el('detail');
  const total = size(file.size);
  if (!file.size) throw new Error('Empty file');
  // Preparation and transmission each process the whole file. Keep one
  // progress bar across both passes and reserve completion for a PC receipt.
  let info = prepared.get(file);
  if (!info) {
    info = {transfer:crypto.getRandomValues(new Uint32Array(4)).join('-')};
    prepared.set(file,info);
  }
  const {transfer} = info;
  if (!info.hash) {
    bar.value = 0;
    detail.textContent = 'Preparing '+total+' on your phone…';
    // Help the PC explain the wait for large videos. Uploads never depend
    // on this optional notice or count it as received file data.
    if (file.size > chunkSize) {
      post('prepare',JSON.stringify({Name:file.name,Size:file.size}),transfer).catch(()=>{});
    }
    const hash = sha256.create();
    for (let pos=0; pos<file.size; pos+=chunkSize) {
      if (paused) return;
      const bytes = await readPiece(file,pos);
      hash.update(new Uint8Array(bytes));
      const read = pos + bytes.byteLength;
      bar.value = 0.5 * read / file.size;
      detail.textContent = 'Preparing on phone · '+size(read)+' of '+total+' read';
    }
    info.hash = hash.hex();
  }
  const id = info.hash;
  const meta = JSON.stringify({Name:file.name,Size:file.size,Hash:id,TimeZone:phoneZone});
  detail.textContent = 'Checking for a copy on your PC…';
  for (let attempt=0; !paused; attempt++) {
    try {
      let result = await post('check',meta,transfer);
      while (result.Status === 'upload' && result.Offset < file.size) {
        if (paused) return;
        const pos = result.Offset;
        bar.value = 0.5 + 0.49 * pos / file.size;
        detail.textContent = pos ? 'Sending to PC · '+size(pos)+' of '+total+' received' : 'Starting upload to PC…';
        const bytes = await readPiece(file,pos);
        if (paused) return;
        const params = new URLSearchParams({hash:id,size:file.size,offset:pos});
        const last = pos + bytes.byteLength === file.size;
        if (last) {
          params.set('name',file.name);
          params.set('zone',phoneZone || '');
          detail.textContent = 'Finishing upload and verifying on PC…';
        }
        result = await post('chunk?'+params,bytes,transfer);
        // Older receivers require a separate request to finish the file.
        if (last && result.Status==='upload') result = await post('check',meta,transfer);
      }
      if (result.Status === 'saved' || result.Status === 'duplicate') {
        recordLocation(result);
        return result.Status;
      }
      // A failed checksum is not a network interruption. Do not silently
      // retransmit an entire video and reset the progress bar.
      prepared.delete(file);
      throw new Error('The PC could not verify this file. Retry it or reselect the original.');
    } catch (err) {
      const retryable = err.name==='TypeError' || err.name==='AbortError' || [409,422].includes(err.code);
      if (!retryable || attempt>=3) throw err;
      detail.textContent = 'Reconnecting…';
      await sleep(1000 * 2**attempt);
    }
  }
}

start.onclick = async () => {
  if (running) {
    paused = true;
    start.disabled = true;
    start.textContent = 'Pausing…';
    return;
  }
  if (!queue.length) {
    queue = failures;
    failures = [];
    el('errors').hidden = true;
    el('list').replaceChildren();
  }
  el('bar').hidden = false;
  running = true;
  paused = false;
  choose.hidden = true;
  el('notice').textContent = '';
  start.textContent = 'Pause';
  // Pin the folder for this batch. A change requires an explicit resume.
  try {
    destination = await post('pair');
  } catch (err) {
    paused = true;
    el('notice').textContent = err.code ? err.message : 'Check your Wi-Fi and resume.';
  }
  while (queue.length && !paused) {
    const file = queue[0];
    el('summary').textContent = file.name;
    try {
      const result = await send(file);
      if (!result) break;
      if (result === 'saved') saved++; else skipped++;
      el('bar').value = 1;
    } catch (err) {
      if (!err.code && err.name === 'TypeError' || [401,412,507].includes(err.code) || err.name==='AbortError') {
        el('notice').textContent = err.code ? err.message : 'Connection lost. Check your Wi-Fi and resume.';
        break;
      }
      failures.push(file);
      const item = document.createElement('li');
      item.textContent = file.name+' — '+err.message;
      el('list').append(item);
      el('errors').hidden = false;
      el('errors').open = true;
    }
    queue.shift();
    counts();
  }
  running = false;
  start.disabled = false;
  choose.hidden = false;
  if (queue.length) {
    el('summary').textContent = 'Paused';
    el('detail').textContent = queue.length+' remaining';
    start.textContent = 'Resume';
  } else {
    el('summary').textContent = failures.length ? 'Some files need attention' : 'Transfer complete';
    el('detail').textContent = saved+skipped+' confirmed on PC';
    el('bar').hidden = !!failures.length;
    choose.textContent = 'Select more files';
    choose.className = '';
    start.hidden = !failures.length;
    start.textContent = 'Retry failed files';
  }
};
pair();
