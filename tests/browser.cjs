const {chromium}=require('playwright-core');
const decode=require('jsqr');
const {PNG}=require('pngjs');
const {spawn}=require('node:child_process');
const {once}=require('node:events');
const fs=require('node:fs');
const assert=require('node:assert/strict');
const folder=fs.mkdtempSync('.build/check-');
let server, browser;
async function connect(page){
 server=spawn('.build/rollsend',['-local','-port','18769','-folder',folder],{stdio:['ignore','pipe','inherit']});
 const [data]=await once(server.stdout,'data');
 await page.goto(data.toString().match(/http:\S+/)[0]);
 const image=await page.locator('img').getAttribute('src');
 const png=PNG.sync.read(await (await page.request.get(new URL(image,page.url()).href)).body());
 const qr=decode(new Uint8ClampedArray(png.data),png.width,png.height);
 assert.equal(qr.data,await page.locator('small').textContent());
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
 await connect(page);
 const video={name:'clip.mov',mimeType:'video/quicktime',buffer:Buffer.alloc(5*1024*1024,42)};
 const choose=async files=>{
 await page.locator('#files').setInputFiles(files);
 await page.locator('#start').click();
 };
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
 await connect(page);
 await choose([video,{...video,name:'renamed.mov'},{...video,buffer:Buffer.from('other')}]);
 await page.getByText('Transfer complete').waitFor();
 assert.deepEqual(offsets,['0','4194304','4194304','0']);
 assert.equal(await page.locator('#counts').textContent(),'2 saved · 1 skipped · 0 failed');
 assert.ok(fs.readFileSync(folder+'/clip.mov').equals(video.buffer));
 assert.equal(fs.readFileSync(folder+'/clip (1).mov','utf8'),'other');
 assert.equal(fs.existsSync(folder+'/renamed.mov'),false);
 console.log('PASS QR, pair, interruption, restart, resume, duplicate, collision and byte comparison');
}
main().catch(e=>{console.error(e);process.exitCode=1}).finally(async()=>{await stop();await browser?.close()});
