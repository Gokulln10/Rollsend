const {chromium}=require('playwright-core');
const decode=require('jsqr');
const {PNG}=require('pngjs');
const {spawn}=require('node:child_process');
const {once}=require('node:events');
const fs=require('node:fs');
const assert=require('node:assert/strict');
const path=require('node:path');
const home=path.resolve(fs.mkdtempSync('.build/check-'));
const folder=path.join(home,'Photos & video');
fs.mkdirSync(folder);
let server, browser;
async function connect(page,desk){
 server=spawn('.build/rollsend',['-local','-port','18769'],{env:{...process.env, HOME:home,XDG_CONFIG_HOME:home,APPDATA:home},stdio:['ignore','pipe','inherit']});
 const [data]=await once(server.stdout,'data');
 await desk.goto(data.toString().match(/http:\S+/)[0]);
 const image=await desk.locator('img').getAttribute('src');
 const png=PNG.sync.read(await (await page.request.get(new URL(image,desk.url()).href)).body());
 const qr=decode(new Uint8ClampedArray(png.data),png.width,png.height);
 assert.equal(qr.data,await desk.locator('small').textContent());
 await page.goto(qr.data);
 await page.getByText('● Paired').waitFor({timeout:5000});
}
async function stop(){
 if(server && server.exitCode===null && !server.signalCode){server.kill();await once(server,'exit')}
}
async function main(){
 browser=await chromium.launch({channel:'chrome',headless:true});
 const page=await browser.newPage({viewport:{width:390,height:844}});
 page.on('pageerror',e=>console.error(e));
 page.setDefaultTimeout(10000);
 const desk=await browser.newPage();
 desk.on('pageerror',e=>console.error(e));
 const stage=label=>desk.locator('#stage').filter({hasText:label}).waitFor({timeout:5000});
 const changeFolder=async dir=>{
  await desk.locator('#folder').fill(dir);
  assert.equal(await desk.locator('img').isVisible(),false);
  assert.notEqual(await desk.locator('#active span').textContent(),dir);
  await Promise.all([desk.waitForEvent('load'),desk.locator('#save').click()]);
  assert.equal(await desk.locator('#active span').textContent(),dir);
  assert.equal(await desk.locator('img').isVisible(),true);
 };
 await connect(page,desk);
 const old=await desk.locator('#folder').inputValue();
 assert.ok(old.startsWith(home));
 const otherTab=await browser.newPage();
 await otherTab.goto(desk.url());
 await desk.locator('#folder').fill(path.join(home,'missing'));
 await desk.locator('#save').click();
 await desk.getByText(/save location has not changed/).waitFor();
 assert.equal(await desk.locator('img').isVisible(),false);
 assert.equal(await desk.locator('#active span').textContent(),old);
 const video={name:'clip.mov',mimeType:'video/quicktime',buffer:Buffer.alloc(5*1024*1024,42)};
 // Place the movie header after a multi-chunk media box.
 const header = video.buffer.length-24;
 video.buffer.writeUInt32BE(header,0);
 video.buffer.write('mdat',4);
 video.buffer.writeUInt32BE(24,header);
 video.buffer.write('moov',header+4);
 video.buffer.writeUInt32BE(16,header+8);
 video.buffer.write('mvhd',header+12);
 video.buffer.writeUInt32BE(0,header+16);
 video.buffer.writeUInt32BE(Date.UTC(2021,6,10)/1000+2082844800,header+20);
 const month=path.join(folder,'2021','07 - July');
 const other=Buffer.from(video.buffer);
 other.write('other',8);
 const choose=async files=>{
 await page.locator('#files').setInputFiles(files);
 await page.locator('#start').click();
 };
 await page.route('**/api/chunk?*',async route=>{
  await changeFolder(folder);
  await route.continue();
 },{times:1});
 await choose([{name:'sample.jpg',mimeType:'image/jpeg',buffer:Buffer.from('photo')}]);
 await page.getByText('Paused',{exact:true}).waitFor();
 await otherTab.locator('#active span').filter({hasText:folder}).waitFor({timeout:6000});
 await otherTab.close();
 assert.equal(fs.existsSync(path.join(old,'Unknown Date','sample.jpg')),false);
 assert.equal(fs.existsSync(path.join(folder,'Unknown Date','sample.jpg')),false);
 await page.locator('#start').click();
 await page.getByText('Transfer complete').waitFor();
 assert.equal(fs.readFileSync(path.join(folder,'Unknown Date','sample.jpg'),'utf8'),'photo');
 if (process.env.ROLLSEND_TEST_HEIC) {
   const original=fs.readFileSync(process.env.ROLLSEND_TEST_HEIC);
   await choose([{name:'IMG_0001.HEIC',mimeType:'image/heic',buffer:original}]);
   await page.getByText('Transfer complete').waitFor();
   assert.ok(fs.readFileSync(path.join(folder,'2026','02 - February','IMG_0001.HEIC')).equals(original));
   console.log('PASS iPhone HEIC fixture and original bytes');
 }
 let offsets=[];
 await page.route('**/api/chunk?*',async route=>{
 offsets.push(new URL(route.request().url()).searchParams.get('offset'));
 if(offsets.length===2) await route.abort();
 else await route.continue();
 });
 await choose([video]);
 await page.waitForFunction(()=>document.querySelector('#detail').textContent.includes('Reconnecting'));
 await page.reload();
 await stage('Receiving');
 assert.equal(await desk.locator('#batch').isVisible(),false);
 assert.equal(await desk.locator('#filename').textContent(),video.name);
 assert.equal(await desk.locator('#percent').textContent(),'80%');
 assert.equal(await desk.locator('#received').evaluate(bar=>bar.value),4194304);
 await desk.getByText('Waiting for data',{exact:true}).waitFor({timeout:16000});
 assert.match(await desk.locator('#activity').textContent(),/No new data/);
 assert.equal(await desk.locator('#percent').textContent(),'80%');
 assert.equal(await desk.locator('#speed').textContent(),'—');
 assert.equal(await desk.locator('#eta').textContent(),'—');
 await stop();
 await desk.getByText(/Receiver offline/).waitFor({timeout:5000});
 assert.equal(await desk.locator('#metrics').isVisible(),false);
 await connect(page,desk);
 assert.equal(await desk.locator('#folder').inputValue(),folder);
 await choose([video,{...video,name:'renamed.mov'},{...video,buffer:other}]);
 await page.getByText('Transfer complete').waitFor();
 assert.deepEqual(offsets,['0','4194304','4194304','0','4194304']);
 assert.equal(await page.locator('#counts').textContent(),'2 saved · 1 skipped · 0 failed');
 assert.ok(fs.readFileSync(path.join(month,'clip.mov')).equals(video.buffer));
 assert.ok(fs.readFileSync(path.join(month,'clip (1).mov')).equals(other));
 assert.equal(fs.existsSync(path.join(month,'renamed.mov')),false);
 assert.deepEqual(fs.readdirSync(old),['.rollsend']);
 assert.deepEqual(fs.readdirSync(path.join(old,'.rollsend')),[]);
 assert.match(await page.locator('#last').textContent(),/2021\/07 - July\/clip \(1\).mov/);
 assert.equal(await page.locator('#paths li').count(),3);
 await desk.locator('#activity').filter({hasText:'clip (1).mov'}).waitFor({timeout:5000});
 assert.match(await desk.locator('#history').textContent(),/Already on PC · 2021\/07 - July\/clip.mov/);
 assert.equal(await desk.locator('#batchPercent').textContent(),'100%');
 assert.equal(await desk.locator('#batchCounts').textContent(),'3 of 3 files confirmed · 2 saved · 1 skipped');
 console.log('PASS PC progress, interruption warning, receiver offline, duplicate and final paths');

 // Lose the PC response to the final chunk. The file must already be visible
 // on disk without waiting for another check from the browser.
 await page.unroute('**/api/chunk?*');
 const lost={...video,name:'lost reply.mov',buffer:Buffer.from(video.buffer)};
 lost.buffer[30]++;
 let sends=0;
 let savedBeforeRetry=false;
 await page.route('**/api/chunk?*',async route=>{
   sends++;
   if (!new URL(route.request().url()).searchParams.has('name')) return route.continue();
   await route.fetch();
   savedBeforeRetry=fs.existsSync(path.join(month,lost.name));
   await route.abort();
 });
 await choose([lost]);
 await page.getByText('Transfer complete').waitFor();
 assert.equal(savedBeforeRetry,true);
 assert.equal(sends,2);
 assert.ok(fs.readFileSync(path.join(month,lost.name)).equals(lost.buffer));
 assert.match(await page.locator('#last').textContent(),/lost reply.mov/);

 // A bad checksum must be visible and must not loop through the video again.
 await page.unroute('**/api/chunk?*');
 const broken={...video,name:'retry.mov',buffer:Buffer.from(video.buffer)};
 broken.buffer[31]++;
 sends=0;
 await page.route('**/api/chunk?*',async route=>{
   sends++;
   const body=route.request().postDataBuffer();
   if (sends===2) body[5]++;
   await route.continue({postData:body});
 });
 await choose([lost,broken]);
 await page.getByText('Some files need attention').waitFor();
 assert.equal(sends,2);
 assert.equal(fs.existsSync(path.join(month,broken.name)),false);
 assert.equal(await page.locator('#errors li').isVisible(),true);
 await stage('Verification failed');
 assert.equal(await desk.locator('#meter').isVisible(),false);
 assert.equal(await desk.locator('#batchPercent').textContent(),'50%');
 assert.equal(await desk.locator('#batchCounts').textContent(),'1 of 2 files confirmed · 0 saved · 1 skipped · 1 failed');
 assert.equal(await desk.locator('#batchEta').textContent(),'Needs attention');
 await page.locator('#start').click();
 await page.getByText('Transfer complete').waitFor();
 await desk.getByText('Batch complete',{exact:true}).waitFor({timeout:5000});
 assert.equal(await desk.locator('#batchCounts').textContent(),'2 of 2 files confirmed · 1 saved · 1 skipped');
 assert.ok(fs.readFileSync(path.join(month,broken.name)).equals(broken.buffer));
 console.log('PASS lost confirmation, checksum failure, explicit retry and saved paths');

 // Eight small files, a verified duplicate and two videos. Hold the first
 // video response with exactly 10 of 40 MiB accounted for across 11 files.
 await page.unroute('**/api/chunk?*');
 const photos=Array.from({length:8},(_,i)=>({
   name:'photo'+i+'.jpg',mimeType:'image/jpeg',buffer:Buffer.alloc(128*1024,i+1)
 }));
 const movie={...video,name:'batch.mov',buffer:Buffer.alloc(20*1024*1024,23)};
 const tail={...video,name:'last.mov',buffer:Buffer.alloc(14*1024*1024,27)};
 let release;
 const gate=new Promise(resolve=>{release=resolve;});
 await page.route(/\/api\/chunk\?.*size=20971520&offset=0$/,async route=>{
   const response=await route.fetch();
   await gate;
   await route.fulfill({response});
 },{times:1});
 await choose([...photos,lost,movie,tail]);
 const waitForQuarter=()=>desk.locator('#batchPercent').filter({hasText:'25%'}).waitFor({timeout:8000});
 await waitForQuarter();
 await desk.reload();
 await waitForQuarter();
 assert.equal(await desk.locator('#batchCounts').textContent(),'9 of 11 files confirmed · 8 saved · 1 skipped');
 assert.equal(await desk.locator('#batchBytes').textContent(),'10.5 MB of 41.9 MB');
 assert.equal(await desk.locator('#percent').textContent(),'20%');
 assert.match(await desk.locator('#batchEta').textContent(),/^Est\. .+ left$/);
 await page.getByText('Ready next · last.mov',{exact:true}).waitFor();
 assert.equal(await desk.locator('#filename').textContent(),movie.name);
 await page.locator('#start').click();
 release();
 await page.getByText('Paused',{exact:true}).waitFor();
 await desk.getByText('Batch paused',{exact:true}).waitFor({timeout:5000});
 assert.equal(await desk.locator('#batchPercent').textContent(),'25%');
 await page.locator('#start').click();
 await page.getByText('Transfer complete').waitFor();
 await desk.getByText('Batch complete',{exact:true}).waitFor({timeout:5000});
 assert.equal(await desk.locator('#batchCounts').textContent(),'11 of 11 files confirmed · 10 saved · 1 skipped');
 assert.equal(await desk.locator('#batchPercent').textContent(),'100%');
 assert.equal(await desk.locator('#batchBytes').textContent(),'41.9 MB of 41.9 MB');
 console.log('PASS byte-weighted batch progress, ETA, refresh, pause, resume, skip, failure and retry');

 // Pause while a pending worker read has become the current file. On
 // resume, a blocked worker must leave all later files usable in order.
 await page.evaluate(()=>{
   window.starts=[];
   window.Worker=class {
     constructor(){if(window.stopped) throw new Error('Workers unavailable');}
     postMessage({file}){window.starts.push(file.name);}
     terminate(){window.stopped=true;}
   };
 });
 const slow={...video,name:'slow.mov',buffer:Buffer.from(video.buffer)};
 slow.buffer[38]++;
 const finalPhoto={...photos[0],name:'final.jpg',buffer:Buffer.from('last file')};
 await choose([photos[0],slow,finalPhoto]);
 await page.getByText('slow.mov',{exact:true}).waitFor();
 assert.deepEqual(await page.evaluate(()=>window.starts),['slow.mov']);
 await page.locator('#start').click();
 await page.getByText('Paused',{exact:true}).waitFor();
 assert.equal(await page.evaluate(()=>window.stopped),true);
 assert.equal(await page.locator('#next').textContent(),'');
 await page.locator('#start').click();
 await page.getByText('Transfer complete').waitFor();
 assert.equal(await page.locator('#counts').textContent(),'2 saved · 1 skipped · 0 failed');
 assert.ok(fs.readFileSync(path.join(month,slow.name)).equals(slow.buffer));
 assert.ok(fs.readFileSync(path.join(folder,'Unknown Date',finalPhoto.name)).equals(finalPhoto.buffer));
 console.log('PASS cancellation while awaiting preparation, fallback without a worker, and duplicate detection');
 console.log('PASS year/month sorting, folder selection, batch pause, folder persistence, QR, pair, interruption, restart, resume, duplicate, collision and byte comparison');
}
main().catch(e=>{console.error(e);process.exitCode=1}).finally(async()=>{await stop();await browser?.close()});
