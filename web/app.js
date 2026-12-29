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
const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));

async function post(path, body) {
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), 180000);
  try {
    const res = await fetch('/api/'+path, {
      method:'POST', headers:{Authorization:'Bearer '+token,'X-Rollsend-Destination':destination}, body, signal:controller.signal
    });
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
  files.value = '';
  failures = [];
  saved = skipped = 0;
  el('list').replaceChildren();
  el('errors').hidden = true;
  el('notice').textContent = '';
  el('summary').textContent = queue.length+' selected';
  el('detail').textContent = size(queue.reduce((n,f)=>n+f.size,0));
  el('transfer').hidden = false;
  el('bar').value = 0;
  counts();
  choose.className = 'secondary';
  choose.textContent = 'Change selection';
  start.hidden = false;
  start.textContent = 'Start transfer';
};
choose.onclick = () => files.click();

async function send(file) {
  const show = (action,n) => {
    el('bar').value = n / file.size;
    el('detail').textContent = action+' · '+Math.floor(100*n/file.size)+'% of '+size(file.size);
  };
  if (!file.size) throw new Error('Empty file');
  const hash = sha256.create();
  for (let pos=0; pos<file.size; pos+=chunkSize) {
    if (paused) return;
    const slice = await file.slice(pos,pos+chunkSize).arrayBuffer();
    hash.update(new Uint8Array(slice));
    show('Checking file',pos+slice.byteLength);
  }
  const id = hash.hex();
  const meta = JSON.stringify({Name:file.name,Size:file.size,Hash:id,TimeZone:phoneZone});
  for (let attempt=0; !paused; attempt++) {
    try {
      let result = await post('check',meta);
      if (result.Status === 'duplicate') return 'duplicate';
      if (result.Status === 'saved') return 'saved';
      while (result.Offset < file.size) {
        if (paused) return;
        const pos = result.Offset;
        show('Sending',pos);
        result = await post('chunk?hash='+id+'&size='+file.size+'&offset='+pos,
          file.slice(pos,pos+chunkSize));
      }
      show('Verifying',file.size);
      result = await post('check',meta);
      if (result.Status === 'saved' || result.Status === 'duplicate') return result.Status;
      throw new Error('Verification failed');
    } catch (err) {
      if ((err.code && err.code !== 409) || attempt >= 3) throw err;
      el('detail').textContent = 'Reconnecting…';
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
    el('bar').value = (saved+skipped)/(saved+skipped+failures.length);
    choose.textContent = 'Select more files';
    choose.className = '';
    start.hidden = !failures.length;
    start.textContent = 'Retry failed files';
  }
};
pair();
