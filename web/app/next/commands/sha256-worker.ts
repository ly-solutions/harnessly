import { sha256Blob } from './sha256';

self.addEventListener('message', ({ data }: MessageEvent<Blob>) => {
  void sha256Blob(data).then(
    (sha) => self.postMessage(sha),
    () => self.postMessage(null),
  );
});
