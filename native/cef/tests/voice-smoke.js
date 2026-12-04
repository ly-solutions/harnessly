// Exercise the actual CEF media stack without an account or voice provider.
// One local peer sends the fake microphone and the other returns a known tone.
window.startVoiceSmoke = async () => {
    const context = new AudioContext();
    const audio = new Audio();
    const client = new RTCPeerConnection();
    const server = new RTCPeerConnection();
    let microphone;
    try {
        await context.resume();
        microphone = await navigator.mediaDevices.getUserMedia({ audio: true });
        await context.audioWorklet.addModule('/voice-worklet.js');
        const meter = new AudioWorkletNode(context, 'meter', { numberOfOutputs: 0 });
        const samples = new Promise((resolve) => {
            meter.port.onmessage = ({ data }) => resolve(data);
        });
        context.createMediaStreamSource(microphone).connect(meter);

        const tone = context.createOscillator();
        const reply = context.createMediaStreamDestination();
        tone.frequency.value = 440;
        tone.connect(reply);
        tone.start();
        client.addTrack(microphone.getAudioTracks()[0], microphone);
        server.addTrack(reply.stream.getAudioTracks()[0], reply.stream);
        client.onicecandidate = ({ candidate }) => {
            if (candidate) server.addIceCandidate(candidate).catch(() => undefined);
        };
        server.onicecandidate = ({ candidate }) => {
            if (candidate) client.addIceCandidate(candidate).catch(() => undefined);
        };
        const playback = new Promise((resolve, reject) => {
            client.ontrack = ({ streams }) => {
                audio.srcObject = streams[0];
                audio.play().then(resolve, reject);
            };
        });
        const offer = await client.createOffer();
        await server.setRemoteDescription(offer);
        await client.setLocalDescription(offer);
        const answer = await server.createAnswer();
        await client.setRemoteDescription(answer);
        await server.setLocalDescription(answer);

        await playback;
        const hasSound = async (peer) =>
            [...(await peer.getStats()).values()].some(({ type, kind, totalAudioEnergy }) =>
                type === 'inbound-rtp' && kind === 'audio' && totalAudioEnergy > 0);
        const deadline = performance.now() + 6_000;
        while (performance.now() < deadline) {
            if (audio.currentTime > 0 && await hasSound(client) && await hasSound(server)) {
                window.voiceSmoke = { samples: await samples, sent: true, played: true };
                return;
            }
            await new Promise(resolve => setTimeout(resolve, 50));
        }
        throw new Error('No non-silent audio in both directions');
    } catch (error) {
        window.voiceSmoke = { error: String(error) };
    } finally {
        audio.pause();
        audio.srcObject = null;
        client.close();
        server.close();
        microphone?.getTracks().forEach(track => track.stop());
        await context.close();
    }
};
