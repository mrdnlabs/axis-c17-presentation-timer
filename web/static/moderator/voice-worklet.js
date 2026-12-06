// AudioWorklet: microphone → 16 kHz mono 16-bit PCM chunks (100 ms) for Gemini
// Live. When the context already runs at 16 kHz it only converts; otherwise it
// averages each output window (a box low-pass) while decimating, carrying
// leftover input samples across 128-sample render blocks so no audio is lost.
class PCM16Capture extends AudioWorkletProcessor {
  constructor() {
    super();
    this.ratio = sampleRate / 16000; // `sampleRate` is the worklet global
    this.pos = 0; // fractional read position within the carried data
    this.carry = new Float32Array(0);
    this.out = new Int16Array(1600);
    this.n = 0;
    this.peak = 0;
  }

  emit(v) {
    const s = v < -1 ? -1 : v > 1 ? 1 : v;
    this.out[this.n++] = s < 0 ? s * 0x8000 : s * 0x7fff;
    const a = s < 0 ? -s : s;
    if (a > this.peak) this.peak = a;
    if (this.n === this.out.length) {
      this.port.postMessage({ pcm: this.out.buffer, peak: this.peak }, [this.out.buffer]);
      this.out = new Int16Array(1600);
      this.n = 0;
      this.peak = 0;
    }
  }

  process(inputs) {
    const ch = inputs[0] && inputs[0][0];
    if (!ch) return true;
    if (this.ratio === 1) {
      for (let i = 0; i < ch.length; i++) this.emit(ch[i]);
      return true;
    }
    let data = ch;
    if (this.carry.length) {
      data = new Float32Array(this.carry.length + ch.length);
      data.set(this.carry);
      data.set(ch, this.carry.length);
    }
    let i = this.pos;
    while (i + this.ratio <= data.length) {
      const start = Math.floor(i);
      const end = Math.floor(i + this.ratio);
      let sum = 0;
      for (let k = start; k < end; k++) sum += data[k];
      this.emit(end > start ? sum / (end - start) : data[start]);
      i += this.ratio;
    }
    const used = Math.floor(i);
    this.carry = data.slice(used);
    this.pos = i - used;
    return true;
  }
}

registerProcessor('pcm16-capture', PCM16Capture);
