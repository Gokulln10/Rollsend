// Loopback-only test relay. Control an in-flight File upload without forcing
// Playwright to materialize its body or changing the shipped browser code.
const http = require('node:http');
const {once} = require('node:events');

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
      headers:{...req.headers,host:target.host,connection:'close'}, agent:false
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
  server.listen(0,'127.0.0.1');
  await once(server,'listening');
  const test = {
    url:'http://127.0.0.1:'+server.address().port+'/'+target.hash,
    uploads:[], plan:()=>null,
    close(){server.close();server.closeAllConnections();}
  };
  return test;
};
