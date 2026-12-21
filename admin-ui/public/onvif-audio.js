// AudioContext 已将麦克风重采样为 8 kHz，每帧输出 20ms 大端 PCM16。
class OnvifMicrophone extends AudioWorkletProcessor {
  frame = new DataView(new ArrayBuffer(320))
  index = 0
  process(inputs) {
    for (const sample of inputs[0]?.[0] || []) {
      this.frame.setInt16(this.index, Math.round(Math.min(1, Math.max(-1, sample)) * 32767))
      this.index += 2
      if (this.index === 320) {
        this.port.postMessage(this.frame.buffer)
        this.index = 0
      }
    }
    return true
  }
}
registerProcessor('onvif-microphone', OnvifMicrophone)
