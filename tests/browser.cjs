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
 await desk.locator('#folder').fill(path.join(home,'missing'));
 await desk.locator('#save').click();
 await desk.getByText(/save location has not changed/).waitFor();
 assert.equal(await desk.locator('img').isVisible(),false);
 assert.equal(await desk.locator('#active span').textContent(),old);
 const video={name:'clip.mov',mimeType:'video/quicktime',buffer:Buffer.alloc(5*1024*1024,42)};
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
 assert.equal(fs.existsSync(path.join(old,'sample.jpg')),false);
 assert.equal(fs.existsSync(path.join(folder,'sample.jpg')),false);
 await page.locator('#start').click();
 await page.getByText('Transfer complete').waitFor();
 assert.equal(fs.readFileSync(path.join(folder,'sample.jpg'),'utf8'),'photo');
 let offsets=[];
 await page.route('**/api/chunk?*',async route=>{
 offsets.push(new URL(route.request().url()).searchParams.get('offset'));
 if(offsets.length===2) await route.abort();
 else await route.continue();
 });
 await choose([video]);
 await page.waitForFunction(()=>document.querySelector('#detail').textContent.includes('Reconnecting'));
 await page.reload();
 await stop();
 await connect(page,desk);
 assert.equal(await desk.locator('#folder').inputValue(),folder);
 await choose([video,{...video,name:'renamed.mov'},{...video,buffer:Buffer.from('other')}]);
 await page.getByText('Transfer complete').waitFor();
 assert.deepEqual(offsets,['0','4194304','4194304','0']);
 assert.equal(await page.locator('#counts').textContent(),'2 saved · 1 skipped · 0 failed');
 assert.ok(fs.readFileSync(folder+'/clip.mov').equals(video.buffer));
 assert.equal(fs.readFileSync(folder+'/clip (1).mov','utf8'),'other');
 assert.equal(fs.existsSync(folder+'/renamed.mov'),false);
 assert.deepEqual(fs.readdirSync(old),['.rollsend']);
 assert.deepEqual(fs.readdirSync(path.join(old,'.rollsend')),[]);
 console.log('PASS folder selection, batch pause, folder persistence, QR, pair, interruption, restart, resume, duplicate, collision and byte comparison');
}
main().catch(e=>{console.error(e);process.exitCode=1}).finally(async()=>{await stop();await browser?.close()});
