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
let batch;
let destination = '';
const size = n => n >= 1e9 ? (n / 1e9).toFixed(2)+' GB' : (n / 1e6).toFixed(1)+' MB';
const prepared = new WeakMap();
const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));

function fileInfo(file) {
  if (!prepared.has(file)) {
    prepared.set(file,{transfer:crypto.getRandomValues(new Uint32Array(4)).join('-')});
  }
  return prepared.get(file);
}

function showPreparation(file, read) {
  el('bar').value = 0.5 * read / file.size;
  el('detail').textContent = read
    ? 'Preparing on phone · '+size(read)+' of '+size(file.size)+' read'
    : 'Preparing '+size(file.size)+' on your phone…';
}

// Reuse one worker for a run. Only send() can advance the queue or contact
// the PC. A speculative read has no effect on receipts or batch counters.
let worker, pending;
function stopPreparation() {
  worker?.terminate();
  worker = null;
  pending?.finish();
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
      if (queue[0] === file) {
        showPreparation(file,data.read);
      } else {
        el('next').textContent = data.hash ? 'Ready next · '+file.name
          : 'Preparing next · '+file.name+' · '+Math.floor(100*data.read/file.size)+'%';
      }
    };
    watch();
    worker.postMessage({file,hashBlockSize});
    el('next').textContent = 'Preparing next · '+file.name;
  } catch {
    fallback();
  }
}

// Each request describes the selection before the current file. Absolute
// counts survive retries and don't require the PC to keep a whole manifest.
function batchSummary() {
  return JSON.stringify({
    Total:batch.total, Size:batch.size, Confirmed:batch.confirmed,
    Saved:saved, Skipped:skipped, Failed:failures.length,
    Rate:batch.elapsed ? Math.round(1000*batch.measured/batch.elapsed) : 0
  });
}

function requestHeaders(transfer) {
  const headers = {Authorization:'Bearer '+token,'X-Rollsend-Destination':destination};
  if (transfer) headers['X-Rollsend-Transfer'] = transfer;
  if (transfer && batch.total>1) headers['X-Rollsend-Batch'] = batchSummary();
  return headers;
}

async function post(path, body, transfer) {
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), path==='batch' ? 1500 : 180000);
  try {
    const res = await fetch('/api/'+path, {method:'POST',headers:requestHeaders(transfer),body,signal:controller.signal});
    if (!res.ok) throw Object.assign(new Error(await res.text()), {code:res.status});
    return res.status === 204 ? null : await res.json();
  } finally { clearTimeout(timeout); }
}

// A pause or a local file read failure can happen before the first upload request.
async function notifyBatch(file, paused) {
  if (batch.total<2 && !paused) return;
  const body = JSON.stringify({Name:file.name,Size:file.size,Paused:paused});
  await post('batch',body,fileInfo(file).transfer).catch(()=>{});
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
let activeUpload;
async function upload(file, offset, info, retry) {
  const params = new URLSearchParams({hash:info.hash,size:file.size,offset,name:file.name,zone:phoneZone || ''});
  const xhr = new XMLHttpRequest();
  xhr.open('POST','/api/upload?'+params);
  for (const [key,value] of Object.entries(requestHeaders(info.transfer))) xhr.setRequestHeader(key,value);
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
    el('bar').value = 0.5 + 0.49 * sent / file.size;
    el('detail').textContent = sent===file.size ? 'Waiting for PC verification…'
      : (retry ? 'Retrying after checksum mismatch' : 'Sending to PC')+' · '+size(sent)+' of '+total+' sent';
  };
  activeUpload = xhr;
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
    activeUpload = null;
  }
}

async function send(file) {
  const bar = el('bar');
  const detail = el('detail');
  el('next').textContent = '';
  if (!file.size) throw new Error('Empty file');
  // Preparation and transmission each process the whole file. Keep one
  // progress bar across both passes and reserve completion for a PC receipt.
  const info = fileInfo(file);
  const started = performance.now();
  const fresh = !info.attempted;
  info.attempted = true;
  const {transfer} = info;
  if (!info.hash) {
    const job = pending?.file === file ? pending : null;
    showPreparation(file,job?.read || 0);
    // Help the PC explain the wait for large videos. Uploads never depend
    // on this optional notice or count it as received file data.
    if (file.size > hashBlockSize) {
      post('prepare',JSON.stringify({Name:file.name,Size:file.size}),transfer).catch(()=>{});
    }
    if (job) await job.ready;
    if (paused) return;
  }
  if (!info.hash) {
    const hash = sha256.create();
    for (let pos=0; pos<file.size; pos+=hashBlockSize) {
      if (paused) return;
      const bytes = await readPiece(file,pos);
      hash.update(new Uint8Array(bytes));
      showPreparation(file,pos + bytes.byteLength);
    }
    info.hash = hash.hex();
  }
  if (paused) return;
  bar.value = 0.5;
  prepareNext(queue[1]);
  const meta = JSON.stringify({Name:file.name,Size:file.size,Hash:info.hash,TimeZone:phoneZone});
  detail.textContent = 'Checking for a copy on your PC…';
  let reconnects = 0, retrying = false;
  while (!paused) {
    try {
      let result = await post('check',meta,transfer);
      const fromStart = fresh && !reconnects && !retrying && result.Offset===0;
      if (result.Status === 'upload') {
        if (paused) return;
        result = await upload(file,result.Offset,info,retrying);
      }
      if (result.Status === 'saved' || result.Status === 'duplicate') {
        // Count only time spent at the front of the queue. Preparation that
        // overlapped the previous upload was already included in its timing.
        if (fromStart && result.Status==='saved') {
          batch.measured += file.size;
          batch.elapsed += performance.now()-started;
        }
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

start.onclick = async () => {
  if (running) {
    paused = true;
    activeUpload?.abort();
    stopPreparation();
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
      batch.confirmed += file.size;
      if (result === 'saved') saved++; else skipped++;
      el('bar').value = 1;
    } catch (err) {
      if (!err.code && err.name === 'TypeError' || [401,412,507].includes(err.code) || err.name==='AbortError') {
        el('notice').textContent = err.code ? err.message : 'Connection lost. Check your Wi-Fi and resume.';
        break;
      }
      await notifyBatch(file,false);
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
  stopPreparation();
  if (paused && queue.length && start.disabled) await notifyBatch(queue[0],true);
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
