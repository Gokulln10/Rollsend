'use strict';
const el = id => document.getElementById(id);
const choose = el('choose'), files = el('files'), start = el('start');
const token = location.hash.slice(1);
el('iphone').hidden = !(/iPhone|iPad|iPod/.test(navigator.userAgent) ||
  (navigator.platform==='MacIntel' && navigator.maxTouchPoints>1));
// A new QR code can open in the same tab with only the fragment changed.
window.addEventListener('hashchange', () => location.reload());
const phoneZone = Intl.DateTimeFormat().resolvedOptions().timeZone;
const hashBlockSize = 1024 * 1024;
const reconnectDelays = [1000, 2000, 4000];
let queue = [], running = false, paused = false, saved = 0, skipped = 0, failures = [];
let batch, slots = [];
let destination = '';
const size = n => n >= 1e9 ? (n / 1e9).toFixed(2)+' GB' : (n / 1e6).toFixed(1)+' MB';
const prepared = new WeakMap();
const sending = new Map();
const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
const identifier = () => crypto.getRandomValues(new Uint32Array(4)).join('-');

function fileInfo(file) {
  if (!prepared.has(file)) {
    prepared.set(file,{transfer:identifier()});
  }
  return prepared.get(file);
}

// Size and a digest of at most three 16 KiB samples narrow the search.
// A sample hit alone can never complete a transfer.
async function sample(file, info) {
  const width = 16*1024;
  if (file.size <= 3*width) {
    info.small = new Uint8Array(await readPiece(file,0,file.size));
    info.hash = sha256(info.small);
    info.sample = info.hash;
    return;
  }
  const hash = sha256.create();
  for (const pos of [0, Math.floor((file.size-width)/2), file.size-width]) {
    if (paused) return;
    hash.update(new Uint8Array(await readPiece(file,pos,pos+width)));
  }
  info.sample = hash.hex();
}

// Wait for one hash update before reading another buffer. This bounds the
// memory used by a slow phone even when the network is fast.
function updateDigest(slot,bytes,first,last) {
  if (!slot.worker && !slot.noWorker) {
    try { slot.worker = new Worker('prepare.js'); }
    catch { slot.noWorker = true; }
  }
  if (!slot.worker) {
    if (first) slot.hash = sha256.create();
    slot.hash.update(new Uint8Array(bytes));
    return last ? slot.hash.hex() : null;
  }
  return new Promise((resolve,reject)=>{
    const worker = slot.worker;
    const stop = ()=>{
      clearTimeout(timer);
      worker.terminate();
      slot.worker = null;
      slot.abortHash = null;
      slot.noWorker = !paused;
      reject(new TypeError('Checksum worker stopped'));
    };
    const timer = setTimeout(stop,30000);
    slot.abortHash = worker.onerror = worker.onmessageerror = stop;
    worker.onmessage = ({data})=>{
      clearTimeout(timer);
      slot.abortHash = null;
      resolve(data);
    };
    try { worker.postMessage({bytes,first,last},[bytes]); }
    catch { stop(); }
  });
}

function socketReply(slot,ws) {
  let timer;
  return new Promise((resolve,reject)=>{
    const fail = ()=>reject(new TypeError('Connection lost'));
    timer = setTimeout(fail,180000);
    slot.stopWaiting = fail;
    ws.onclose = ws.onerror = fail;
    ws.onmessage = e=>{
      let result;
      try { result=JSON.parse(e.data); } catch { return fail(); }
      if (result.Code) reject(Object.assign(new Error(result.Error),{code:result.Code}));
      else resolve(result);
    };
  }).finally(()=>{
    clearTimeout(timer);
    slot.stopWaiting = null;
    ws.onerror = ws.onclose = ws.onmessage = null;
  });
}

async function connectStream(slot,info,offset) {
  const {file} = slot;
  try {
    const ws = slot.ws = new WebSocket('ws://'+location.host+'/api/stream');
    ws.onopen = ()=>ws.send(JSON.stringify({
      Token:token,Destination:destination,Transfer:info.transfer,
      Batch:batch.total>1 ? batchSummary(slot) : '',
      Name:file.name,Size:file.size,Sample:info.sample,TimeZone:phoneZone,Offset:offset
    }));
    const result = await socketReply(slot,ws);
    if (result.Status!=='ready') throw new TypeError('No stream confirmation');
    return ws;
  } catch (err) {
    // Some networks block WebSocket upgrades. The existing HTTP transport
    // can still deliver the file with a precomputed full checksum.
    if (err.code || paused) throw err;
    slot.noStream = true;
    throw new TypeError('Streaming unavailable');
  }
}

function sendingProgress(slot,sent,retry) {
  const {file,bar,detail} = slot;
  bar.value = 0.99 * sent / file.size;
  detail.textContent = sent===file.size ? 'Waiting for PC verification…'
    : (retry ? 'Retrying after checksum mismatch' : 'Sending to PC')+' · '+size(sent)+' of '+size(file.size)+' sent';
}

// For a resume, hash the saved prefix locally before opening the socket.
// For a possible duplicate, compute the entire digest without transmitting
// any media. Otherwise send and hash each buffer in a single pass.
async function digestFile(slot,info,offset=null) {
  const {file,detail} = slot;
  let ws;
  try {
    for (let pos=0; pos<file.size;) {
      if (paused) return;
      if (pos===offset) {
        ws = await connectStream(slot,info,offset);
        sendingProgress(slot,pos,false);
      }
      if (ws) {
        // Keep at most a few MiB queued. WebSocket.send snapshots the bytes
        // synchronously, so the same buffer can then go to the worker.
        const deadline = performance.now()+180000;
        while (ws.bufferedAmount>3*1024*1024) {
          if (paused) return;
          if (ws.readyState!==WebSocket.OPEN || performance.now()>deadline) throw new TypeError('Stream interrupted');
          await sleep(10);
        }
      } else {
        detail.textContent = (offset===null ? 'Checking full checksum' : 'Checking saved portion')+
          ' · '+size(pos)+' of '+size(offset || file.size);
      }
      const limit = offset!==null && pos<offset ? offset : file.size;
      const end = Math.min(pos+hashBlockSize,limit);
      const bytes = await readPiece(file,pos,end);
      if (paused) return;
      if (ws) {
        if (ws.readyState!==WebSocket.OPEN) throw new TypeError('Stream interrupted');
        ws.send(bytes);
        sendingProgress(slot,end,false);
      }
      const hash = await updateDigest(slot,bytes,pos===0,end===file.size);
      if (end===file.size) info.hash=hash;
      pos=end;
    }
    if (ws && !paused) {
      if (ws.readyState!==WebSocket.OPEN) throw new TypeError('Stream interrupted');
      ws.send(info.hash);
      return await socketReply(slot,ws);
    }
  } finally {
    slot.ws?.close();
    slot.ws = null;
  }
}

// Each slot reports only its own preceding receipts. The other slot may
// finish many files during one long upload. Use wall time for their joint rate.
function batchSummary(slot) {
  const elapsed = batch.elapsed + performance.now() - batch.started;
  return JSON.stringify({
    ID:batch.id, Slot:slot.index, Total:batch.total, Size:batch.size,
    Confirmed:slot.confirmed, Saved:slot.saved, Skipped:slot.skipped, Failed:slot.failed,
    Rate:elapsed ? Math.round(1000*batch.measured/elapsed) : 0
  });
}

function requestHeaders(slot) {
  const headers = {Authorization:'Bearer '+token,'X-Rollsend-Destination':destination};
  if (slot) headers['X-Rollsend-Transfer'] = fileInfo(slot.file).transfer;
  if (slot && batch.total>1) headers['X-Rollsend-Batch'] = batchSummary(slot);
  return headers;
}

async function post(path, body, slot) {
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), path==='batch' ? 1500 : 180000);
  try {
    const res = await fetch('/api/'+path, {method:'POST',headers:requestHeaders(slot),body,signal:controller.signal});
    if (!res.ok) throw Object.assign(new Error(await res.text()), {code:res.status});
    return res.status === 204 ? null : await res.json();
  } finally { clearTimeout(timeout); }
}

// A pause or a local file read failure can happen before the first upload request.
async function notifyBatch(slot, paused) {
  if (batch.total<2 && !paused) return;
  const {file} = slot;
  const body = JSON.stringify({Name:file.name,Size:file.size,Paused:paused});
  await post('batch',body,slot).catch(()=>{});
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
  el('mode').hidden = queue.length < 2;
  batch = {total:queue.length, size:queue.reduce((n,f)=>n+f.size,0), confirmed:0, measured:0, elapsed:0};
  failures = [];
  saved = skipped = 0;
  el('list').replaceChildren();
  el('errors').hidden = true;
  el('notice').textContent = '';
  el('last').textContent = '';
  el('paths').replaceChildren();
  el('locations').hidden = true;
  el('summary').textContent = queue.length+' selected';
  el('detail').textContent = size(batch.size);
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

// Hash incrementally without loading an entire video into JavaScript memory.
async function readPiece(file,pos,end) {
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

// XHR reports upload progress for a native File/Blob body. It may have sent
// more than the PC saved, so only a fresh /check can supply a resume offset.
async function upload(slot, offset, info, retry) {
  const {file} = slot;
  const params = new URLSearchParams({hash:info.hash,sample:info.sample,size:file.size,offset,name:file.name,zone:phoneZone || ''});
  const xhr = new XMLHttpRequest();
  xhr.open('POST','/api/upload?'+params);
  for (const [key,value] of Object.entries(requestHeaders(slot))) xhr.setRequestHeader(key,value);
  xhr.setRequestHeader('Content-Type','application/octet-stream');
  let timer;
  const watch = ()=>{
    clearTimeout(timer);
    timer = setTimeout(()=>xhr.abort(),180000);
  };
  const progress = loaded=>{
    watch();
    sendingProgress(slot,Math.min(file.size,offset+loaded),retry);
  };
  slot.xhr = xhr;
  try {
    return await new Promise((resolve,reject)=>{
      xhr.upload.onprogress = e=>progress(e.loaded);
      xhr.upload.onload = ()=>progress(file.size-offset);
      xhr.onabort = ()=>reject(new DOMException('Upload stopped','AbortError'));
      xhr.onerror = ()=>reject(new TypeError('Connection lost'));
      xhr.onload = ()=>{
        if (xhr.status!==200) {
          reject(Object.assign(new Error(xhr.responseText),{code:xhr.status}));
          return;
        }
        try { resolve(JSON.parse(xhr.responseText)); }
        catch { reject(new TypeError('Missing receipt')); }
      };
      progress(0);
      const source = info.small || file;
      xhr.send(offset ? source.slice(offset) : source);
    });
  } finally {
    clearTimeout(timer);
    slot.xhr = null;
  }
}

async function send(slot) {
  const {file,detail} = slot;
  if (!file.size) throw new Error('Empty file');
  const info = fileInfo(file);
  const fresh = !info.attempted;
  info.attempted = true;
  detail.textContent = 'Checking for a copy on your PC…';
  if (!info.sample) await sample(file,info);
  if (paused) return;
  // Serialize equal samples, including coincidental matches. Each selection
  // still needs its own full checksum before the PC confirms a duplicate.
  const key = info.sample+'-'+file.size;
  if (sending.has(key)) {
    detail.textContent = 'Checking a possible match…';
    await sending.get(key).catch(()=>{});
    if (paused) return;
  }
  const result = transferFile(slot, info, fresh);
  sending.set(key,result);
  try {
    return await result;
  } finally {
    sending.delete(key);
    delete info.small;
  }
}

async function transferFile(slot, info, fresh) {
  const {file,bar,detail} = slot;
  const meta = ()=>JSON.stringify({Name:file.name,Size:file.size,Sample:info.sample,Hash:info.hash,TimeZone:phoneZone});
  detail.textContent = 'Checking for a copy on your PC…';
  let reconnects = 0, retrying = false;
  while (!paused) {
    try {
      let result = await post('check',meta(),slot);
      if (result.Status==='candidate' || (slot.noStream && !info.hash)) {
        await digestFile(slot,info);
        if (paused) return;
        result = await post('check',meta(),slot);
      }
      const fromStart = fresh && !reconnects && !retrying && result.Offset===0;
      if (result.Status === 'upload') {
        if (paused) return;
        result = info.hash ? await upload(slot,result.Offset,info,retrying)
          : await digestFile(slot,info,result.Offset);
        if (!result && paused) return;
      }
      if (result.Status === 'saved' || result.Status === 'duplicate') {
        if (fromStart && result.Status==='saved') batch.measured += file.size;
        recordLocation(result);
        return result.Status;
      }
      if (result.Status !== 'corrupt') throw new Error('Unexpected response from PC.');
      // The PC has removed the invalid partial file. Reuse the original digest
      // for one complete retransmission, independent of the network retry limit.
      if (!retrying) {
        retrying = true;
        detail.textContent = 'Verification failed. Retrying the entire file…';
        bar.value = 0;
        continue;
      }
      delete info.hash;
      throw new Error('Verification failed twice. Check the original on your phone, then retry.');
    } catch (err) {
      if (paused) return;
      const retryable = err.name==='TypeError' || err.name==='AbortError' || [409,422].includes(err.code);
      if (!retryable || reconnects>=reconnectDelays.length) throw err;
      detail.textContent = 'Reconnecting…';
      await sleep(reconnectDelays[reconnects++]);
    }
  }
}

function pauseAll() {
  paused = true;
  start.disabled = true;
  start.textContent = 'Pausing…';
  for (const slot of slots) {
    slot.xhr?.abort();
    slot.stopWaiting?.();
    slot.ws?.close();
    slot.abortHash?.();
  }
}

// Claim one file synchronously before awaiting anything. A slot retains its
// current file on pause, so only unconfirmed work returns to the queue.
async function runSlot(slot) {
  while (queue.length && !paused) {
    const file = slot.file = queue.shift();
    slot.summary.textContent = file.name;
    slot.bar.value = 0;
    try {
      const result = await send(slot);
      if (!result) break;
      batch.confirmed += file.size;
      slot.confirmed += file.size;
      if (result === 'saved') {
        saved++;
        slot.saved++;
        slot.detail.textContent = 'Saved on PC';
      } else {
        skipped++;
        slot.skipped++;
        slot.detail.textContent = 'Already on PC';
      }
      slot.bar.value = 1;
    } catch (err) {
      if (paused) break;
      if (err.name==='TypeError' || [401,412,507].includes(err.code) || err.name==='AbortError') {
        el('notice').textContent = err.code ? err.message : 'Connection lost. Check your Wi-Fi and resume.';
        pauseAll();
        break;
      }
      await notifyBatch(slot,false);
      slot.failed++;
      failures.push(file);
      slot.detail.textContent = 'Needs attention';
      const item = document.createElement('li');
      item.textContent = file.name+' — '+err.message;
      el('list').append(item);
      el('errors').hidden = false;
      el('errors').open = true;
    }
    slot.file = null;
    counts();
  }
}

start.onclick = async () => {
  if (running) {
    pauseAll();
    return;
  }
  if (!queue.length) {
    queue = failures;
    failures = [];
    el('errors').hidden = true;
    el('list').replaceChildren();
    counts();
  }
  const parallel = queue.length>1 && el('parallel').checked;
  el('mode').hidden = true;
  el('second').hidden = !parallel;
  el('bar').hidden = false;
  running = true;
  paused = false;
  choose.hidden = true;
  el('notice').textContent = '';
  start.textContent = 'Pause';
  // A resume gets a new run ID. Count all earlier receipts exactly once,
  // even if the user switches between parallel and sequential uploads.
  batch.id = identifier();
  slots = [{index:0,summary:el('summary'),detail:el('detail'),bar:el('bar'),
    confirmed:batch.confirmed,saved,skipped,failed:failures.length}];
  if (parallel) slots.push({index:1,summary:el('summary2'),detail:el('detail2'),bar:el('bar2'),
    confirmed:0,saved:0,skipped:0,failed:0});
  // Pin the folder for this batch. A change requires an explicit resume.
  try {
    destination = await post('pair');
  } catch (err) {
    paused = true;
    el('notice').textContent = err.code ? err.message : 'Check your Wi-Fi and resume.';
  }
  if (!paused) {
    batch.started = performance.now();
    await Promise.all(slots.map(runSlot));
    for (const slot of slots) slot.worker?.terminate();
    const interrupted = slots.filter(slot=>slot.file);
    queue.unshift(...interrupted.map(slot=>slot.file));
    await Promise.all(interrupted.map(slot=>notifyBatch(slot,true)));
    batch.elapsed += performance.now()-batch.started;
  }
  slots = [];
  running = false;
  start.disabled = false;
  choose.hidden = false;
  el('second').hidden = true;
  el('mode').hidden = (queue.length || failures.length)<2;
  if (queue.length) {
    el('summary').textContent = 'Paused';
    el('detail').textContent = queue.length+' remaining';
    el('bar').hidden = parallel;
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
