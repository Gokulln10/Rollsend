// Exercise the PC-only workflow with a local inbox, including a repeat import.
const {chromium,webkit}=require('playwright-core');
const {spawn}=require('node:child_process');
const {once}=require('node:events');
const fs=require('node:fs');
const path=require('node:path');
const assert=require('node:assert/strict');
const engine=process.argv[2] || 'chrome';
const home=path.resolve(fs.mkdtempSync('.build/inbox-'));
const inbox=path.join(home,'iPhone Inbox'), output=path.join(home,'Backup');
fs.mkdirSync(inbox);
const photo=path.join(inbox,'IMG_1234.HEIC'), movie=path.join(inbox,'IMG_20250103_102010.MOV');
if (process.env.ROLLSEND_TEST_HEIC) fs.copyFileSync(process.env.ROLLSEND_TEST_HEIC,photo);
else fs.writeFileSync(photo,Buffer.from('test file without metadata'));
const bytes=(Number(process.env.TEST_MIB) || 4)*1024*1024+130;
const file=fs.openSync(movie,'w');
fs.writeSync(file,Buffer.from('test movie'));
fs.ftruncateSync(file,bytes);
fs.closeSync(file);
fs.writeFileSync(path.join(inbox,'notes.txt'),'skip this');

async function run(){
 const server=spawn('.build/rollsend',['-local','-port',engine==='webkit'?'18807':'18806','-folder',output],
  {env:{...process.env,HOME:home,APPDATA:home,XDG_CONFIG_HOME:home},stdio:['ignore','pipe','inherit']});
 let browser;
 try {
  const [data]=await once(server.stdout,'data');
  server.stdout.resume();
  browser=engine==='webkit'?await webkit.launch():await chromium.launch({channel:'chrome'});
  const desk=await browser.newPage();
  const errors=[];
  desk.on('pageerror',err=>{errors.push(err.message);console.error(err)});
  desk.setDefaultTimeout(15000);
  await desk.goto(data.toString().match(/http:\S+/)[0]);
  await desk.getByText('Receiver online').waitFor();
  await desk.locator('#iphoneTip').click();
  assert.equal(await desk.locator('#servers').textContent(),'smb://127.0.0.1');
  const phone=await browser.newPage({userAgent:'Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X)'});
  await phone.goto(await desk.locator('article small').textContent());
  await phone.getByText('● Paired').waitFor();
  assert.ok(await phone.locator('#iphone').isVisible());
  await phone.close();
  if(process.env.PREVIEW) {
   // Redact the temporary pairing link and image.
   await desk.screenshot({path:'.build/import-pc.png',fullPage:true,mask:[desk.locator('article')]});
  }
  await desk.locator('#inbox').fill(output);
  await desk.locator('#importStart').click();
  await desk.getByText(/Choose separate folders/).waitFor();
  await desk.locator('#inbox').fill(inbox);
  for(const expected of ['2 saved · 0 duplicates','0 saved · 2 duplicates']){
   await desk.locator('#importStart').click();
   await desk.locator('#importCounts').filter({hasText:expected+' · 0 failed · 1 ignored'}).waitFor({timeout:90000});
   assert.equal(await desk.locator('#importStatus').textContent(),'Import complete');
   assert.equal(await desk.locator('#active span').textContent(),output);
   assert.equal(await desk.locator('#importProblem').textContent(),'');
   console.log('PASS',engine,bytes,'byte movie and HEIC,',expected);
   await desk.reload();
   await desk.locator('#importStatus').filter({hasText:'Import complete'}).waitFor();
   assert.equal(await desk.locator('#inbox').inputValue(),inbox);
  }
  const photoDir=process.env.ROLLSEND_TEST_HEIC?'2026/02 - February':'Unknown Date';
  for (const [src,dir] of [[photo,photoDir],[movie,'2025/01 - January']]) {
   const dest=path.join(output,dir,path.basename(src));
   assert.equal(fs.statSync(src).size,fs.statSync(dest).size);
   const hash=async f=>{
    const h=require('node:crypto').createHash('sha256');
    for await (const chunk of fs.createReadStream(f)) h.update(chunk);
    return h.digest('hex');
   };
   assert.equal(await hash(src),await hash(dest));
  }
  fs.writeFileSync(path.join(inbox,'empty.mov'),'');
  await desk.locator('#importStart').click();
  await desk.locator('#importErrors').filter({hasText:'empty.mov'}).waitFor({timeout:90000});
  await desk.locator('#importStatus').filter({hasText:'Some files need attention'}).waitFor({timeout:90000});
  assert.equal(await desk.locator('#importBar').evaluate(bar=>bar.value),3);
  await desk.setViewportSize({width:390,height:844});
  assert.ok(await desk.evaluate(()=>document.body.scrollWidth<=innerWidth));
  assert.deepEqual(errors,[]);
  console.log('PASS',engine,'inbox errors, reload, folder separation, capture dates and file integrity');
 }finally{
  server.kill();
  await browser?.close();
  fs.rmSync(home,{recursive:true,force:true});
 }
}
run().catch(e=>{console.error(e);process.exitCode=1});
