'use strict';
importScripts('sha256.min.js');

// Only the next File handle crosses into this worker. Read one small slice
// at a time and send back progress and the final digest, never file data.
self.onmessage = async ({data:{file,hashBlockSize}}) => {
  try {
    const hash = sha256.create();
    for (let pos=0; pos<file.size; pos+=hashBlockSize) {
      const end = Math.min(pos+hashBlockSize,file.size);
      const bytes = await file.slice(pos,end).arrayBuffer();
      if (bytes.byteLength !== end-pos) throw new Error('Incomplete read');
      hash.update(new Uint8Array(bytes));
      self.postMessage({read:end, hash:end===file.size ? hash.hex() : null});
    }
  } catch {
    // A phone media provider may only support reads on the main page.
    self.postMessage({failed:true});
  }
};
