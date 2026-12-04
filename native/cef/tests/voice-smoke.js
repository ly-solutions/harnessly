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
        await context.audioWorklet.addModule('/voice-worklet.js');
        const meters = [];
        const signal = (stream) => new Promise(resolve => {
            const meter = new AudioWorkletNode(context, 'meter');
            const source = context.createMediaStreamSource(stream);
            meters.push([source, meter]);
            meter.port.onmessage = ({ data }) => resolve(data);
            // The meter leaves its output buffer silent while inspecting its input.
            source.connect(meter).connect(context.destination);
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
        } catch (error) {
            const [clientStats, serverStats] = await Promise.all([client.getStats(), server.getStats()]);
            const energy = (stats, type) => [...stats.values()]
                .find(entry => entry.type === type && entry.kind === 'audio')?.totalAudioEnergy ?? null;
            window.voiceSmoke = {
                error: String(error),
                sourceEnergy: energy(clientStats, 'media-source'),
                uplinkEnergy: energy(serverStats, 'inbound-rtp'),
            };
        } finally {
            clearTimeout(timeout);
            for (const [source, meter] of meters) {
                source.disconnect();
                meter.disconnect();
            }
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
