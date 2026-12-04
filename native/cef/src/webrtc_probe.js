(() => {
  if (typeof RTCPeerConnection !== "function" || globalThis.__rtcProbe) return;
  const trace = [];
  Object.defineProperty(globalThis, "__rtcProbe", { value: trace });
  const mark = (kind, detail = "") =>
    trace.push({ at: Date.now(), kind, detail });
  globalThis.RTCPeerConnection = new Proxy(RTCPeerConnection, {
    construct(target, args, current) {
      const peer = Reflect.construct(target, args, current);
      mark("peer");
      peer.addEventListener("icegatheringstatechange", () =>
        mark("gather", peer.iceGatheringState),
      );
      peer.addEventListener("icecandidate", ({ candidate }) => {
        if (candidate)
          mark(
            candidate.type || "candidate",
            candidate.address?.endsWith(".local") ? "mDNS" : "",
          );
      });
      return peer;
    },
  });
})();
