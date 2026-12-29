// Disk-backed files through a real receiver and a loopback relay. Hold both
// streams in the middle of their request bodies before testing recovery.
const {chromium,webkit}=require('playwright-core');
const {spawn}=require('node:child_process');
const {once}=require('node:events');
const fs=require('node:fs');
const assert=require('node:assert/strict');
const path=require('node:path');
const relay=require('./relay.cjs');

const engine=process.argv[2] || 'chrome';
const root=path.resolve(fs.mkdtempSync('.build/parallel-'));
const folder=path.join(root,'Backup');
const mib=1024*1024;
function media(name,mb,value){
  const src=path.join(root,name);
  fs.writeFileSync(src,Buffer.alloc(mb*mib,value));
  return src;
}
function verify(src){
  assert.ok(fs.readFileSync(path.join(folder,'Unknown Date',path.basename(src))).equals(fs.readFileSync(src)));
}
async function run(){
  let browser,link;
  const port=engine==='webkit'?'18783':'18784';
  const server=spawn('.build/rollsend',['-local','-port',port,'-folder',folder],
    {env:{...process.env,HOME:root,XDG_CONFIG_HOME:root,APPDATA:root},stdio:['ignore','pipe','inherit']});
  try {
    const [first]=await once(server.stdout,'data');
    server.stdout.resume();
    browser=engine==='webkit'?await webkit.launch():await chromium.launch({channel:'chrome'});
    const desk=await browser.newPage();
    const phone=await browser.newPage({isMobile:true,hasTouch:true,viewport:{width:390,height:844}});
    const errors=[];
    for(const page of [desk,phone]){
      page.setDefaultTimeout(15000);
      page.on('pageerror',err=>{errors.push(err.message);console.error(err)});
    }
    await desk.goto(first.toString().match(/http:\S+/)[0]);
    link=await relay(await desk.locator('small').textContent());
    await phone.goto(link.url);
    await phone.getByText('● Paired').waitFor();
    const click=()=>phone.locator('#start').click();
    const choose=async files=>{
      link.uploads.length=0;
      await phone.locator('#files').setInputFiles(files);
      assert.equal(await phone.getByLabel('Upload two files at once').isChecked(),true);
      await click();
    };
    const waitForBatch=value=>desk.locator('#batchPercent').filter({hasText:value}).waitFor();
    const complete=async counts=>{
      await phone.getByText('Transfer complete',{exact:true}).waitFor();
      await desk.locator('#batchCounts').filter({hasText:counts}).waitFor();
      await desk.getByText('Batch complete',{exact:true}).waitFor();
      assert.equal(await desk.locator('#batchPercent').textContent(),'100%');
      assert.equal(await desk.locator('#batchCounts').textContent(),counts);
    };
    const large=media('large.mov',20,45);
    const other=media('other.mp4',12,46);
    const photos=Array.from({length:8},(_,i)=>media('photo'+i+'.jpg',1,i+1));
    const files=[large,other,...photos];
    let release;
    const gate=new Promise(resolve=>{release=resolve;});
    link.plan=p=>({at:(p.get('name')==='large.mov'?4:2)*mib,wait:gate});
    await choose(files);
    await waitForBatch('15%');
    assert.equal(link.uploads.length,2);
    assert.equal(link.streams,2);
    assert.equal(await phone.locator('#second').isVisible(),true);
    assert.equal(await desk.locator('#filename').textContent(),'large.mov');
    assert.equal(await desk.locator('#filename2').textContent(),'other.mp4');
    assert.equal(await desk.locator('#received').evaluate(e=>e.value),4*mib);
    assert.equal(await desk.locator('#received2').evaluate(e=>e.value),2*mib);
    assert.match(await desk.locator('#batchSpeed').textContent(),/\/s combined/);
    assert.match(await desk.locator('#batchEta').textContent(),/^Est\. .+ left$/);
    if(process.env.PREVIEW){
      await desk.locator('#monitor').screenshot({path:'.build/parallel-pc.png'});
      await phone.screenshot({path:'.build/parallel-phone.png',fullPage:true});
    }
    await click();
    await phone.getByText('Paused',{exact:true}).waitFor();
    await desk.getByText('Batch paused',{exact:true}).waitFor();
    assert.equal(await desk.locator('#batchPercent').textContent(),'15%');
    release();
    let finish;
    const slow=new Promise(resolve=>{finish=resolve;});
    link.plan=p=>p.get('name')==='large.mov'?{at:2*mib,wait:slow}:null;
    await click();
    await waitForBatch('65%');
    await desk.reload();
    await waitForBatch('65%');
    assert.equal(await desk.locator('#batchCounts').textContent(),'9 of 10 files confirmed · 9 saved · 0 skipped');
    assert.equal(await desk.locator('#filename').textContent(),'large.mov');
    assert.equal(await desk.locator('#received').evaluate(e=>e.value),6*mib);
    finish();
    await complete('10 of 10 files confirmed · 10 saved · 0 skipped');
    assert.deepEqual(link.uploads.filter(u=>u.name==='large.mov').map(u=>u.offset),[0,4*mib]);
    assert.deepEqual(link.uploads.filter(u=>u.name==='other.mp4').map(u=>u.offset),[0,2*mib]);
    assert.equal(link.uploads.length,12);
    files.forEach(verify);
    console.log('PASS',engine,'two simultaneous streams, independent offsets, pause, out-of-order completion, batch totals and refresh');

    const copies=[media('original.mov',6,52),media('copy.mov',6,52)];
    let unlock;
    const lock=new Promise(resolve=>{unlock=resolve;});
    link.plan=()=>({at:mib,wait:lock});
    await choose(copies);
    await phone.getByText('Checking a possible match…').waitFor();
    unlock();
    await complete('2 of 2 files confirmed · 1 saved · 1 skipped');
    assert.equal(link.uploads.length,1);
    verify(path.join(root,link.uploads[0].name));

    const damaged=media('repair.mp4',7,57), good=media('good.mov',9,58);
    let firstAttempt=true;
    const cut=2*mib+137;
    link.plan=p=>{
      if(p.get('name')==='repair.mp4' && firstAttempt){
        firstAttempt=false;
        return {at:cut,drop:true,corrupt:true};
      }
    };
    await choose([damaged,good]);
    await complete('2 of 2 files confirmed · 2 saved · 0 skipped');
    assert.deepEqual(link.uploads.filter(u=>u.name==='repair.mp4').map(u=>u.offset),[0,cut,0]);
    assert.equal(link.uploads.filter(u=>u.name==='good.mov').length,1);
    verify(good);
    verify(damaged);
    console.log('PASS',engine,'identical files share one upload, reconnection and full checksum retry affect only the damaged file');

    // Switch to one stream with a verified duplicate and two partials.
    const more=[media('next.mov',5,62),media('last.mov',8,63)];
    let resume;
    const hold=new Promise(resolve=>{resume=resolve;});
    link.plan=()=>({at:mib,wait:hold});
    await choose([good,...more]);
    await waitForBatch('50%');
    await click();
    await phone.getByText('Paused',{exact:true}).waitFor();
    resume();
    link.plan=()=>null;
    await phone.getByLabel('Upload two files at once').uncheck();
    await click();
    await complete('3 of 3 files confirmed · 2 saved · 1 skipped');
    assert.deepEqual(link.uploads.map(u=>u.offset),[0,0,mib,mib]);
    more.forEach(verify);
    console.log('PASS',engine,'switch to sequential uploads with previous receipts and both resume positions intact');
    assert.deepEqual(errors,[]);
  }finally{
    link?.close();
    if(server.exitCode===null) server.kill();
    await browser?.close();
    fs.rmSync(root,{recursive:true,force:true});
  }
}
run().catch(err=>{console.error(err);process.exitCode=1});
