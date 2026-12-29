'use strict';
importScripts('sha256.min.js');

// One worker per active upload. The browser transfers ownership of each
// buffer here after queuing the same bytes on the socket.
let hash;
self.onmessage = ({data:{bytes,first,last}})=>{
  if (first) hash = sha256.create();
  hash.update(new Uint8Array(bytes));
  self.postMessage(last ? hash.hex() : null);
  if (last) hash = null;
};
