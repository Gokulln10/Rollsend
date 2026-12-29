// Use a real file on disk, since in-memory picker mocks miss file-backed Blob issues.
const { chromium, webkit } = require('playwright-core');
const assert = require('node:assert/strict');
const { spawn } = require('node:child_process');
const { once } = require('node:events');
const fs = require('node:fs');
const path = require('node:path');
const crypto = require('node:crypto');
const relay = require('./relay.cjs');

const engine = process.argv[2] || 'webkit';
const root = path.resolve(fs.mkdtempSync('.build/large-'));
const folder = path.join(root, 'Custom backup');
const file = path.join(root, 'IMG_4200.MOV');
const size = Number(process.env.TEST_MIB || 520)*1024*1024+317;
const expected = path.join(folder, '2024','08 - August','IMG_4200.MOV');

function video() {
  // A synthetic QuickTime container with distinct bytes in each 1 MiB block.
  const fd = fs.openSync(file,'wx');
  const block = Buffer.alloc(1024*1024);
  const first = Buffer.alloc(28);
  first.writeUInt32BE(20);
  first.write('ftypqt  ',4);
  first.write('qt  ',16);
  first.writeUInt32BE(size-20-24,20);
  first.write('mdat',24);
  fs.writeSync(fd,first);
  for (let pos=first.length;pos<size-24;pos+=block.length) {
    block.fill(crypto.createHash('sha256').update(String(pos)).digest());
    fs.writeSync(fd,block,0,Math.min(size-24-pos,block.length));
  }
  const last = Buffer.alloc(24);
  last.writeUInt32BE(24);
  last.write('moov',4);
  last.writeUInt32BE(16,8);
  last.write('mvhd',12);
  last.writeUInt32BE(Date.UTC(2024,7,14)/1000+2082844800,20);
  fs.writeSync(fd,last);
  fs.closeSync(fd);
}

async function digest(filename) {
  const hash = crypto.createHash('sha256');
  for await (const chunk of fs.createReadStream(filename)) hash.update(chunk);
  return hash.digest('hex');
}

async function pipeline(page,desk,link) {
  const first=path.join(root,'first.mov');
  const last=path.join(root,'last.jpg');
  fs.writeFileSync(first,Buffer.alloc(5*1024*1024,53));
  fs.writeFileSync(last,Buffer.alloc(1024,42));
  const calls=[];
  page.on('request',request=>{
    if (/\/api\/(check|prepare)$/.test(request.url())) calls.push(JSON.parse(request.postData()).Name);
  });
  await page.evaluate(()=>{
    // A queued video should stay untouched until its own turn.
    window.reads=0;
    const slice=File.prototype.slice;
    File.prototype.slice=function(...args){
      if (this.name==='IMG_4200.MOV') window.reads++;
      return slice.apply(this,args);
    };
  });
  await page.locator('#files').setInputFiles([first,file,last]);
  await page.locator('#parallel').uncheck();
  let release;
  const gate=new Promise(resolve=>{release=resolve;});
  link.plan=params=>params.get('name')==='first.mov' ? {at:4194304,wait:gate} : null;
  await page.locator('#start').click();
  try {
    await desk.getByText('Receiving',{exact:true}).waitFor({timeout:10000});
    await desk.waitForFunction(()=>document.querySelector('#received').value===4194304);
    assert.equal(await page.locator('#summary').textContent(),'first.mov');
    assert.equal(await desk.locator('#filename').textContent(),'first.mov');
    assert.equal(await desk.locator('#received').evaluate(bar=>bar.value),4194304);
    assert.ok(calls.every(name=>name==='first.mov'),'next file contacted the PC early');
    assert.equal(await page.evaluate(()=>window.reads),0);
    console.log('PASS next file not read while sequential upload is in flight');
  } finally {
    release();
  }
  await page.getByText('Transfer complete',{exact:true}).waitFor({timeout:180000});
  await desk.getByText('Batch complete',{exact:true}).waitFor({timeout:6000});
  assert.equal(await page.locator('#counts').textContent(),'3 saved · 0 skipped · 0 failed');
  assert.equal(await page.evaluate(()=>window.reads),3+Math.ceil(size/(1024*1024)));
  assert.deepEqual(link.uploads.map(x=>x.name),['first.mov','IMG_4200.MOV','last.jpg']);
  assert.deepEqual(calls.filter(name=>name!=='first.mov'),['IMG_4200.MOV','last.jpg']);
  for (const [src,dest] of [[first,path.join(folder,'Unknown Date','first.mov')],[file,expected],[last,path.join(folder,'Unknown Date','last.jpg')]]) {
    assert.equal(await digest(dest),await digest(src));
  }
  console.log('PASS sequential uploads, one checksum per file, batch completion and identical bytes');
}

async function run(){
  video();
  let browser,link;
  const port=engine==='webkit'?'18773':'18774';
  const server=spawn('.build/rollsend',['-local','-port',port,'-folder',folder],
    {env:{...process.env,HOME:root,XDG_CONFIG_HOME:root,APPDATA:root},stdio:['ignore','pipe','inherit']});
  try {
    const [first]=await once(server.stdout,'data');
    server.stdout.on('data',s=>console.log(s.toString().trim()));
    browser=engine==='webkit'?await webkit.launch():await chromium.launch({channel:'chrome'});
    const desk=await browser.newPage();
    desk.on('pageerror',e=>console.error(e));
    await desk.goto(first.toString().match(/http:\S+/)[0]);
    const page=await browser.newPage({isMobile:true,hasTouch:true,viewport:{width:390,height:844}});
    page.on('pageerror',e=>console.error(e));
    page.on('console',msg=>console.log(msg.text()));
    link=await relay(await desk.locator('small').textContent());
    await page.goto(link.url);
    await page.getByText('● Paired').waitFor();
    if (process.env.TEST_PIPELINE==='1') {
      await pipeline(page,desk,link);
      return;
    }
    await page.locator('#files').setInputFiles(file);
    if (process.env.TEST_RECOVERY==='1') {
      // Resume from a file on disk, including an unaligned
      // offset past a disk checkpoint for a large movie.
      const cut=Math.min(65*1024*1024+137,Math.floor(size/2));
      link.plan=()=>link.uploads.length===0 ? {at:cut,drop:true,corrupt:true} : null;
      await page.locator('#start').click();
      await page.getByText('Transfer complete',{exact:true}).waitFor({timeout:180000});
      assert.deepEqual(link.uploads.map(u=>[u.offset,u.bytes]),[[0,size],[cut,size-cut],[0,size]]);
      assert.equal(await page.locator('#counts').textContent(),'1 saved · 0 skipped · 0 failed');
      assert.equal(await digest(expected),await digest(file));
      assert.ok(link.streams>=1);
      console.log('PASS',engine,'resumed at',cut,'bytes, then resent the entire video after a checksum mismatch');
      return;
    }
    await page.evaluate(()=>{
      const bar=document.querySelector('#bar'),detail=document.querySelector('#detail');
      window.earlyComplete=false;
      window.readBytes=0;
      const slice=File.prototype.slice;
      File.prototype.slice=function(...args){
        const part=slice.apply(this,args);
        window.readBytes+=part.size;
        return part;
      };
      const send=WebSocket.prototype.send;
      WebSocket.prototype.send=function(data){
        if (typeof data==='string' && data.startsWith('{')) {
          window.quickBytes=window.readBytes;
          window.hashBeforeUpload=Boolean(JSON.parse(data).Hash);
        } else if (typeof data==='string') {
          window.finalDigest=data;
        } else if (!window.firstBuffer) {
          window.firstBuffer=window.readBytes;
        }
        return send.call(this,data);
      };
      let last='',prev=0;
      new MutationObserver(()=>{
        if (bar.value<prev) window.reset=true;
        prev=bar.value;
        if (bar.value===1 && document.querySelector('#counts').textContent.startsWith('0 saved')) window.earlyComplete=true;
        const action=detail.textContent.split(' · ')[0];
        if (last!==action||bar.value===1)console.log(detail.textContent,'bar',bar.value);
        last=action;
      }).observe(detail,{childList:true,subtree:true});
    });
    const multiple=size>4194304;
    let releaseUpload;
    const gate=new Promise(resolve=>{releaseUpload=resolve;});
    if (multiple) link.plan=()=>({at:4194304,wait:gate});
    await page.locator('#start').click();
    if (multiple) {
      await desk.getByText('Receiving',{exact:true}).waitFor({timeout:180000});
      await desk.waitForFunction(()=>document.querySelector('#received').value===4194304);
      assert.deepEqual(await desk.locator('#received').evaluate(bar=>[bar.value,bar.max]),[4194304,size]);
      assert.equal(await desk.locator('#metrics').isVisible(),true);
      assert.match(await desk.locator('#speed').textContent(),/^\d+(\.\d+)? [KM]?B\/s$/);
      assert.match(await desk.locator('#eta').textContent(),/^(< 1s|\d+s|\d+m \d+s|\d+h \d+m)$/);
      assert.equal(fs.existsSync(expected),false);
      releaseUpload();
    }
    await page.waitForFunction(()=>/Transfer complete|Paused|Some files need attention/.test(document.querySelector('#summary').textContent),null,{timeout:180000});
    console.log(engine,size,'bytes',link.uploads.length,'upload requests',await page.locator('#counts').textContent(),await page.locator('#list').textContent());
    assert.equal(await page.locator('#counts').textContent(),'1 saved · 0 skipped · 0 failed');
    const original=await digest(file);
    assert.equal(await digest(expected),original);
    if(size>49152){
      const reads=await page.evaluate(()=>[window.quickBytes,window.hashBeforeUpload,window.firstBuffer,window.readBytes,window.finalDigest]);
      assert.deepEqual(reads,[49152,false,49152+Math.min(size,1048576),49152+size,original]);
      assert.equal(link.streams,1);
      console.log('PASS 48 KiB upfront, one streaming read, SHA-256 delivered after the bytes');
    }
    assert.deepEqual(link.uploads,[{name:path.basename(file),offset:0,bytes:size}]);
    assert.equal(await page.locator('#last').textContent(),'Saved on PC · 2024/08 - August/IMG_4200.MOV');
    assert.equal(await page.evaluate(()=>window.earlyComplete),false,'reported 100% before the PC confirmed saving');
    assert.ok(!await page.evaluate(()=>window.reset),'progress moved backwards');
    await desk.getByText('Saved',{exact:true}).waitFor({timeout:5000});
    assert.equal(await desk.locator('#percent').textContent(),'100%');
    assert.equal(await desk.locator('#metrics').isVisible(),false);
    assert.equal(await desk.locator('#activity').textContent(),'Saved in 2024/08 - August/IMG_4200.MOV');
    assert.equal(await desk.locator('#received').evaluate(bar=>bar.value),size);
    console.log('PASS saved video and progress');
  } finally {
    link?.close();
    if(server.exitCode===null)server.kill();
    await browser?.close();
    fs.rmSync(root,{recursive:true,force:true});
  }
}
run().catch(err=>{console.error(err);process.exitCode=1;});
