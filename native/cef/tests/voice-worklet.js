class Meter extends AudioWorkletProcessor {
    process(inputs) {
        if (inputs[0]?.[0]?.some(sample => Math.abs(sample) > 0.001)) {
            this.port.postMessage(true);
            return false;
        }
        return true;
    }
}
registerProcessor('meter', Meter);
