'use strict';
const el = id => document.getElementById(id);
const choose = el('choose'), files = el('files'), start = el('start');
const token = location.hash.slice(1);
// A new QR code can open in the same tab with only the fragment changed.
window.addEventListener('hashchange', () => location.reload());
const phoneZone = Intl.DateTimeFormat().resolvedOptions().timeZone;
const hashBlockSize = 4 * 1024 * 1024;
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

function showPreparation({file,bar,detail}, read) {
  bar.value = 0.5 * read / file.size;
  detail.textContent = read
    ? 'Preparing on phone · '+size(read)+' of '+size(file.size)+' read'
    : 'Preparing '+size(file.size)+' on your phone…';
}

// Both upload slots share one worker and at most one extra prepared file.
let worker, pending, nextFile;
function stopPreparation() {
  worker?.terminate();
  worker = null;
  pending?.finish();
  nextFile = null;
  el('next').textContent = '';
}

function prepareNext(file) {
  if (!file?.size || paused || pending || batch.serial || fileInfo(file).hash) return;
  const job = {file,read:0};
  pending = job;
  job.ready = new Promise(resolve=>{
    job.finish = ()=>{
      clearTimeout(job.timer);
      pending = null;
      resolve();
    };
  });
  const fallback = ()=>{
    if (pending !== job) return;
    batch.serial = true;
    stopPreparation();
  };
  // Don't let an unavailable worker or a stalled media provider block the
  // queue. The foreground path retries reads when the file becomes current.
  const watch = ()=>{
    clearTimeout(job.timer);
    job.timer = setTimeout(fallback,30000);
  };
  try {
    if (!worker) worker = new Worker('prepare.js');
    worker.onerror = worker.onmessageerror = fallback;
    worker.onmessage = ({data})=>{
      if (pending !== job) return;
      if (data.failed) return fallback();
      job.read = data.read;
      if (data.hash) {
        fileInfo(file).hash = data.hash;
        job.finish();
      } else {
        watch();
      }
      if (job.slot) {
        showPreparation(job.slot,data.read);
      } else {
        el('next').textContent = data.hash ? 'Ready next · '+file.name
          : 'Preparing next · '+file.name+' · '+Math.floor(100*data.read/file.size)+'%';
      }
    };
    watch();
    worker.postMessage({file,hashBlockSize});
    nextFile = file;
    el('next').textContent = 'Preparing next · '+file.name;
  } catch {
    fallback();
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
  stopPreparation();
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
async function readPiece(file,pos) {
  const end = Math.min(pos+hashBlockSize,file.size);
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
  const {file,bar,detail} = slot;
  const params = new URLSearchParams({hash:info.hash,size:file.size,offset,name:file.name,zone:phoneZone || ''});
  const xhr = new XMLHttpRequest();
  xhr.open('POST','/api/upload?'+params);
  for (const [key,value] of Object.entries(requestHeaders(slot))) xhr.setRequestHeader(key,value);
  xhr.setRequestHeader('Content-Type','application/octet-stream');
  let timer;
  const watch = ()=>{
    clearTimeout(timer);
    timer = setTimeout(()=>xhr.abort(),180000);
  };
  const total = size(file.size);
  const progress = loaded=>{
    watch();
    const sent = Math.min(file.size,offset+loaded);
    bar.value = 0.5 + 0.49 * sent / file.size;
    detail.textContent = sent===file.size ? 'Waiting for PC verification…'
      : (retry ? 'Retrying after checksum mismatch' : 'Sending to PC')+' · '+size(sent)+' of '+total+' sent';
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
      xhr.send(offset ? file.slice(offset) : file);
    });
  } finally {
    clearTimeout(timer);
    slot.xhr = null;
  }
}

async function send(slot) {
  const {file,bar,detail} = slot;
  if (file === nextFile) {
    nextFile = null;
    el('next').textContent = '';
  }
  if (!file.size) throw new Error('Empty file');
  // Preparation and transmission each process the whole file. Keep one
  // progress bar across both passes and reserve completion for a PC receipt.
  const info = fileInfo(file);
  const fresh = !info.attempted;
  info.attempted = true;
  if (!info.hash) {
    const job = pending?.file === file ? pending : null;
    showPreparation(slot,job?.read || 0);
    // Help the PC explain the wait for large videos. Uploads never depend
    // on this optional notice or count it as received file data.
    if (file.size > hashBlockSize) {
      post('prepare',JSON.stringify({Name:file.name,Size:file.size}),slot).catch(()=>{});
    }
    if (job) {
      job.slot = slot;
      await job.ready;
    }
    if (paused) return;
  }
  if (!info.hash) {
    const hash = sha256.create();
    for (let pos=0; pos<file.size; pos+=hashBlockSize) {
      if (paused) return;
      const bytes = await readPiece(file,pos);
      hash.update(new Uint8Array(bytes));
      showPreparation(slot,pos + bytes.byteLength);
    }
    info.hash = hash.hex();
  }
  if (paused) return;
  bar.value = 0.5;
  prepareNext(queue[0]);
  // Equal files share a partial on the PC. Let its owner finish, then ask
  // the PC to verify the duplicate, including after an interrupted upload.
  const key = info.hash;
  if (sending.has(key)) {
    detail.textContent = 'Waiting for an identical file…';
    await sending.get(key).catch(()=>{});
    if (paused) return;
  }
  const result = transferFile(slot, info, fresh);
  sending.set(key,result);
  try {
    return await result;
  } finally {
    sending.delete(key);
  }
}

async function transferFile(slot, info, fresh) {
  const {file,bar,detail} = slot;
  const meta = JSON.stringify({Name:file.name,Size:file.size,Hash:info.hash,TimeZone:phoneZone});
  detail.textContent = 'Checking for a copy on your PC…';
  let reconnects = 0, retrying = false;
  while (!paused) {
    try {
      let result = await post('check',meta,slot);
      const fromStart = fresh && !reconnects && !retrying && result.Offset===0;
      if (result.Status === 'upload') {
        if (paused) return;
        result = await upload(slot,result.Offset,info,retrying);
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
        bar.value = 0.5;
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
  for (const slot of slots) slot.xhr?.abort();
  stopPreparation();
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
    if (parallel) prepareNext(queue[1]);
    await Promise.all(slots.map(runSlot));
    stopPreparation();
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
