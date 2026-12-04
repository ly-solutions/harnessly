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
        microphone = await navigator.mediaDevices.getUserMedia({
            audio: { echoCancellation: false, noiseSuppression: false, autoGainControl: false },
        });
        const recording = microphone.getAudioTracks()[0];
        if (!/fake/i.test(recording.label)) throw new Error(`Expected a fake microphone, got ${recording.label}`);
        await context.audioWorklet.addModule('/voice-worklet.js');
        const silentOutput = context.createGain();
        silentOutput.gain.value = 0;
        silentOutput.connect(context.destination);
        const signal = (stream) => new Promise(resolve => {
            const meter = new AudioWorkletNode(context, 'meter');
            meter.port.onmessage = ({ data }) => resolve(data);
            context.createMediaStreamSource(stream).connect(meter).connect(silentOutput);
        });
        const progress = { samples: false, sent: false, played: false };
        const complete = (stage) => (value) => {
            progress[stage] = value;
            return value;
        };
        const samples = signal(microphone).then(complete('samples'));

        const tone = context.createOscillator();
        const reply = context.createMediaStreamDestination();
        tone.frequency.value = 440;
        tone.connect(reply);
        tone.start();
        client.addTrack(recording, microphone);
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
        const uplink = new Promise((resolve) => {
            server.ontrack = ({ streams }) => resolve(signal(streams[0]));
        }).then(complete('sent'));
        const offer = await client.createOffer();
        await server.setRemoteDescription(offer);
        await client.setLocalDescription(offer);
        const answer = await server.createAnswer();
        await client.setRemoteDescription(answer);
        await server.setLocalDescription(answer);

        const received = () => client.getStats().then(stats =>
            [...stats.values()].some(({ type, kind, totalAudioEnergy }) =>
                type === 'inbound-rtp' && kind === 'audio' && totalAudioEnergy > 0));
        const played = async () => {
            await playback;
            while (context.state !== 'closed' && !(audio.currentTime > 0 && await received())) {
                await new Promise(resolve => setTimeout(resolve, 50));
            }
            return true;
        };
        let timeout;
        try {
            const [captured, sent, heard] = await Promise.race([
                Promise.all([samples, uplink, played().then(complete('played'))]),
                new Promise((_, reject) => {
                    timeout = setTimeout(() => {
                        reject(new Error(`Incomplete voice (${JSON.stringify(progress)}; ICE ${client.iceConnectionState}/${server.iceConnectionState})`));
                    }, 8_000);
                }),
            ]);
            window.voiceSmoke = { samples: captured, sent, played: heard };
        } finally {
            clearTimeout(timeout);
        }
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
