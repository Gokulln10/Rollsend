// Loopback-only test relay. Control an in-flight File upload without forcing
// Playwright to materialize its body or changing the shipped browser code.
const http = require('node:http');
const {once} = require('node:events');
const {WebSocket,WebSocketServer} = require('ws');

module.exports = async function relay(url) {
  const target = new URL(url);
  const server = http.createServer(async (req,res)=>{
    const address = new URL(req.url,target);
    const upload = address.pathname==='/api/upload';
    const options = upload ? (test.plan(address.searchParams) || {}) : {};
    if (upload) test.uploads.push({
      name:address.searchParams.get('name'),
      offset:Number(address.searchParams.get('offset')),
      bytes:Number(req.headers['content-length'])
    });
    const upstream = http.request({
      hostname:'127.0.0.1', port:target.port, path:req.url, method:req.method,
      headers:{...req.headers,connection:'close'}, agent:false
    },reply=>{
      if (options.loseReply) {
        reply.resume();
        res.destroy();
        return;
      }
      res.writeHead(reply.statusCode,reply.headers);
      reply.pipe(res);
    });
    upstream.on('error',()=>res.destroy());
    res.on('close',()=>upstream.destroy());
    req.on('error',()=>upstream.destroy());
    if (!options.at && !options.corrupt) {
      req.pipe(upstream);
      return;
    }
    let sent=0;
    try {
      for await (let data of req) {
        if (options.corrupt && !sent) data[0]^=1;
        if (options.at && sent<options.at && sent+data.length>=options.at) {
          const prefix=data.subarray(0,options.at-sent);
          await new Promise(resolve=>upstream.write(prefix,resolve));
          sent+=prefix.length;
          data=data.subarray(prefix.length);
          if (options.drop) {
            upstream.socket.end();
            res.destroy();
            return;
          }
          await options.wait;
        }
        if (upstream.destroyed) return;
        if (!upstream.write(data)) await once(upstream,'drain');
        sent+=data.length;
      }
      upstream.end();
    } catch {
      upstream.destroy();
      res.destroy();
    }
  });
  const sockets=new WebSocketServer({server,path:'/api/stream',perMessageDeflate:false});
  sockets.on('connection',client=>{
    const pc=new WebSocket('ws://127.0.0.1:'+target.port+'/api/stream',{origin:target.origin});
    let options, sent=0;
    const stop=()=>{client.terminate();pc.terminate();};
    pc.on('error',stop);
    client.on('error',stop);
    client.on('close',()=>pc.close());
    pc.on('close',()=>client.close());
    pc.on('message',data=>{
      if (options.loseReply && JSON.parse(data).Status==='saved') return stop();
      if (client.readyState===WebSocket.OPEN) client.send(data,{binary:false});
    });
    const send=(data,binary)=>new Promise((resolve,reject)=>{
      pc.send(data,{binary},err=>err ? reject(err) : resolve());
    });
    let chain=once(pc,'open').catch(stop);
    client.on('message',(data,binary)=>{
      client.pause();
      chain=chain.then(async()=>{
        if (pc.readyState!==WebSocket.OPEN) return;
        if (!options) {
          const {Name,Size,Offset}=JSON.parse(data);
          const params=new URLSearchParams({name:Name,size:Size,offset:Offset});
          options=test.plan(params) || {};
          test.streams++;
          test.uploads.push({name:Name,offset:Offset,bytes:Size-Offset});
        } else if (binary) {
          if (options.corrupt && !sent) data[0]^=1;
          if (options.at && sent<options.at && sent+data.length>=options.at) {
            const n=options.at-sent;
            await send(data.subarray(0,n),true);
            sent+=n;
            if (options.drop) {pc.close();client.terminate();return;}
            await options.wait;
            data=data.subarray(n);
          }
          sent+=data.length;
        } else if (options.loseChecksum) {
          pc.close();
          client.terminate();
          return;
        }
        if (data.length) await send(data,binary);
        client.resume();
      }).catch(stop);
    });
  });
  server.listen(0,'127.0.0.1');
  await once(server,'listening');
  const test = {
    url:'http://127.0.0.1:'+server.address().port+'/'+target.hash,
    uploads:[], streams:0, plan:()=>null,
    close(){
      for (const client of sockets.clients) client.terminate();
      sockets.close();server.close();server.closeAllConnections();
    }
  };
  return test;
};
