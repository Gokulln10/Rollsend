const {chromium}=require('playwright-core');
const decode=require('jsqr');
const {PNG}=require('pngjs');
const {spawn}=require('node:child_process');
const {once}=require('node:events');
const fs=require('node:fs');
const assert=require('node:assert/strict');
const path=require('node:path');
const relay=require('./relay.cjs');
const home=path.resolve(fs.mkdtempSync('.build/check-'));
const folder=path.join(home,'Photos & video');
fs.mkdirSync(folder);
let server, browser, link;
async function connect(page,desk){
 server=spawn('.build/rollsend',['-local','-port','18769'],{env:{...process.env, HOME:home,XDG_CONFIG_HOME:home,APPDATA:home},stdio:['ignore','pipe','inherit']});
 const [data]=await once(server.stdout,'data');
 await desk.goto(data.toString().match(/http:\S+/)[0]);
 const image=await desk.locator('img').getAttribute('src');
 const png=PNG.sync.read(await (await page.request.get(new URL(image,desk.url()).href)).body());
 const qr=decode(new Uint8ClampedArray(png.data),png.width,png.height);
 assert.equal(qr.data,await desk.locator('small').textContent());
 link=await relay(qr.data);
 await page.goto(link.url);
 await page.getByText('● Paired').waitFor({timeout:5000});
}
async function stop(){
 link?.close();
 link=null;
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
 // Place the movie header after a large media box.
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
 if(files.length>1) await page.locator('#parallel').uncheck();
 await page.locator('#start').click();
 };
 await page.route('**/api/upload?*',async route=>{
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
 link.plan=()=>({at:4194304,drop:true});
 await choose([video]);
 await page.waitForFunction(()=>document.querySelector('#detail').textContent.includes('Reconnecting'));
 await page.reload();
 await stage('Receiving');
 await desk.locator('#percent').filter({hasText:'80%'}).waitFor();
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
 assert.deepEqual(link.uploads.map(u=>[u.offset,u.bytes]),[[4194304,1048576],[0,5242880]]);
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

 // Interrupt a stream between disk writes. The next request sends just the tail.
 const cut=2*1024*1024+137;
 const dropped={...video,name:'dropped.mov',buffer:Buffer.from(video.buffer)};
 dropped.buffer[29]++;
 link.uploads.length=0;
 link.plan=()=>link.uploads.length===0 ? {at:cut,drop:true} : null;
 await choose([dropped]);
 await page.getByText('Transfer complete').waitFor();
 assert.deepEqual(link.uploads.map(u=>[u.offset,u.bytes]),[[0,dropped.buffer.length],[cut,dropped.buffer.length-cut]]);
 assert.ok(fs.readFileSync(path.join(month,dropped.name)).equals(dropped.buffer));
 console.log('PASS automatic recovery at an unaligned byte offset');

 // A lost receipt must be recovered without a second upload.
 const lost={...video,name:'lost reply.mov',buffer:Buffer.from(video.buffer)};
 lost.buffer[30]++;
 link.uploads.length=0;
 link.plan=()=>({loseReply:true});
 await choose([lost]);
 await page.waitForFunction(()=>document.querySelector('#detail').textContent.includes('Reconnecting'));
 assert.ok(fs.existsSync(path.join(month,lost.name)));
 await page.getByText('Transfer complete').waitFor();
 assert.equal(link.uploads.length,1);
 assert.ok(fs.readFileSync(path.join(month,lost.name)).equals(lost.buffer));
 assert.match(await page.locator('#last').textContent(),/lost reply.mov/);

 // Verification failure discards all bytes, even after a partial resume.
 const repaired={...video,name:'repaired.mov',buffer:Buffer.from(video.buffer)};
 repaired.buffer[32]++;
 link.uploads.length=0;
 link.plan=()=>link.uploads.length===0 ? {at:cut,drop:true,corrupt:true} : null;
 await choose([repaired]);
 await page.getByText('Transfer complete').waitFor();
 assert.deepEqual(link.uploads.map(u=>[u.offset,u.bytes]),[[0,5242880],[cut,5242880-cut],[0,5242880]]);
 assert.equal(await page.locator('#counts').textContent(),'1 saved · 0 skipped · 0 failed');
 assert.ok(fs.readFileSync(path.join(month,repaired.name)).equals(repaired.buffer));

 // Persistent corruption must stop after the one automatic full retry.
 const broken={...video,name:'retry.mov',buffer:Buffer.from(video.buffer)};
 broken.buffer[31]++;
 link.uploads.length=0;
 link.plan=()=>({corrupt:true});
 await choose([lost,broken]);
 await page.getByText('Some files need attention').waitFor();
 assert.deepEqual(link.uploads.map(u=>[u.offset,u.bytes]),[[0,5242880],[0,5242880]]);
 assert.equal(fs.existsSync(path.join(month,broken.name)),false);
 assert.equal(await page.locator('#errors li').isVisible(),true);
 await stage('Verification failed');
 assert.equal(await desk.locator('#meter').isVisible(),false);
 assert.equal(await desk.locator('#batchPercent').textContent(),'50%');
 assert.equal(await desk.locator('#batchCounts').textContent(),'1 of 2 files confirmed · 0 saved · 1 skipped · 1 failed');
 assert.equal(await desk.locator('#batchEta').textContent(),'Needs attention');
 link.plan=()=>null;
 await page.locator('#start').click();
 await page.getByText('Transfer complete').waitFor();
 await desk.getByText('Batch complete',{exact:true}).waitFor({timeout:5000});
 assert.equal(await desk.locator('#batchCounts').textContent(),'2 of 2 files confirmed · 1 saved · 1 skipped');
 assert.ok(fs.readFileSync(path.join(month,broken.name)).equals(broken.buffer));
 console.log('PASS lost confirmation, automatic full checksum retry, retry limit and manual retry');

 // Eight small files, a verified duplicate and two videos. Hold the first
 // video stream with exactly 10 of 40 MiB accounted for across 11 files.
 link.uploads.length=0;
 const photos=Array.from({length:8},(_,i)=>({
   name:'photo'+i+'.jpg',mimeType:'image/jpeg',buffer:Buffer.alloc(128*1024,i+1)
 }));
 const movie={...video,name:'batch.mov',buffer:Buffer.alloc(20*1024*1024,23)};
 const tail={...video,name:'last.mov',buffer:Buffer.alloc(14*1024*1024,27)};
 let release;
 const gate=new Promise(resolve=>{release=resolve;});
 link.plan=p=>p.get('name')===movie.name && p.get('offset')==='0' ? {at:4194304,wait:gate} : null;
 await choose([...photos,lost,movie,tail]);
 const waitForQuarter=()=>desk.locator('#batchPercent').filter({hasText:'25%'}).waitFor({timeout:8000});
 await waitForQuarter();
 await desk.reload();
 await waitForQuarter();
 assert.equal(await desk.locator('#batchCounts').textContent(),'9 of 11 files confirmed · 8 saved · 1 skipped');
 assert.equal(await desk.locator('#batchBytes').textContent(),'10.5 MB of 41.9 MB');
 assert.equal(await desk.locator('#percent').textContent(),'20%');
 assert.match(await desk.locator('#batchEta').textContent(),/^Est\. .+ left$/);
 assert.equal(await desk.locator('#filename').textContent(),movie.name);
 await page.locator('#start').click();
 await page.getByText('Paused',{exact:true}).waitFor();
 await desk.getByText('Batch paused',{exact:true}).waitFor({timeout:5000});
 release();
 assert.equal(await desk.locator('#batchPercent').textContent(),'25%');
 await page.locator('#start').click();
 await page.getByText('Transfer complete').waitFor();
 await desk.getByText('Batch complete',{exact:true}).waitFor({timeout:5000});
 assert.equal(await desk.locator('#batchCounts').textContent(),'11 of 11 files confirmed · 10 saved · 1 skipped');
 assert.equal(await desk.locator('#batchPercent').textContent(),'100%');
 assert.equal(await desk.locator('#batchBytes').textContent(),'41.9 MB of 41.9 MB');
 assert.deepEqual(link.uploads.filter(u=>u.name===movie.name).map(u=>u.offset),[0,4194304]);
 console.log('PASS byte-weighted batch progress, ETA, refresh, pause, resume, skip, failure and retry');

 // When the PC receives every byte but no digest it must keep the partial
 // private. A new check with the complete digest publishes it without reupload.
 const trailer={...video,name:'trailer.mov',buffer:Buffer.from(video.buffer)};
 trailer.buffer[36]++;
 link.uploads.length=0;
 link.plan=()=>({loseChecksum:true});
 await choose([trailer]);
 await page.waitForFunction(()=>document.querySelector('#detail').textContent.includes('Reconnecting'));
 assert.equal(fs.existsSync(path.join(month,trailer.name)),false);
 await page.getByText('Transfer complete').waitFor();
 assert.equal(link.uploads.length,1);
 assert.ok(fs.readFileSync(path.join(month,trailer.name)).equals(trailer.buffer));

 // The same samples and size with different bytes elsewhere must never skip.
 const collision={...trailer,name:'collision.mov',buffer:Buffer.from(trailer.buffer)};
 collision.buffer[100000]++;
 link.plan=()=>null;
 link.uploads.length=0;
 await choose([collision,{...collision,name:'renamed collision.mov'}]);
 await page.getByText('Transfer complete').waitFor();
 assert.equal(await page.locator('#counts').textContent(),'1 saved · 1 skipped · 0 failed');
 assert.equal(link.uploads.length,1);
 assert.ok(fs.readFileSync(path.join(month,collision.name)).equals(collision.buffer));
 console.log('PASS lost checksum recovery, sample collisions, renamed duplicates');

 // A pause must cancel a blocked hash worker and retain an exact resume point.
 await page.evaluate(()=>{
   window.Worker=class {
     constructor(){if(window.stopped) throw new Error('Workers unavailable');}
     postMessage(){window.blocked=true;}
     terminate(){window.stopped=true;}
   };
 });
 const slow={...video,name:'slow.mov',buffer:Buffer.from(video.buffer)};
 slow.buffer[38]++;
 const finalPhoto={...photos[0],name:'final.jpg',buffer:Buffer.from('last file')};
 await choose([slow,photos[0],finalPhoto]);
 await page.getByText('slow.mov',{exact:true}).waitFor();
 await page.waitForFunction(()=>window.blocked);
 await page.locator('#start').click();
 await page.getByText('Paused',{exact:true}).waitFor();
 assert.equal(await page.evaluate(()=>window.stopped),true);
 await page.locator('#start').click();
 await page.getByText('Transfer complete').waitFor();
 assert.equal(await page.locator('#counts').textContent(),'2 saved · 1 skipped · 0 failed');
 assert.ok(fs.readFileSync(path.join(month,slow.name)).equals(slow.buffer));
 assert.ok(fs.readFileSync(path.join(folder,'Unknown Date',finalPhoto.name)).equals(finalPhoto.buffer));
 console.log('PASS cancellation while hashing during upload, fallback without a worker, and duplicate detection');
 await page.evaluate(()=>{window.WebSocket=undefined;});
 const fallback={...video,name:'fallback.mov',buffer:Buffer.from(video.buffer)};
 fallback.buffer[43]++;
 link.uploads.length=0;
 const streams=link.streams;
 await choose([fallback]);
 await page.getByText('Transfer complete').waitFor();
 assert.equal(link.streams,streams);
 assert.equal(link.uploads.length,1);
 assert.ok(fs.readFileSync(path.join(month,fallback.name)).equals(fallback.buffer));
 console.log('PASS verified HTTP fallback without WebSockets or workers');
 console.log('PASS year/month sorting, folder selection, batch pause, folder persistence, QR, pair, interruption, restart, resume, duplicate, collision and byte comparison');
}
main().catch(e=>{console.error(e);process.exitCode=1}).finally(async()=>{await stop();await browser?.close()});
