import AVFoundation
import Darwin
import Foundation

@main
enum Dictation {
  static func main() async {
    let arguments = Array(CommandLine.arguments.dropFirst())
    guard arguments.count == 2 else { exit(64) }
    let file = URL(fileURLWithPath: arguments[1])
    do {
      let language = Locale.current.identifier(.bcp47)
      let text: String
      switch arguments[0] {
      case "transcribe":
        let locale = try await AppleSpeechEngine.prepare(language)
        text = try await AppleSpeechEngine.transcribe(locale, file: file)
      case "dictate":
        let locale = try await AppleSpeechEngine.prepare(language)
        guard await AVCaptureDevice.requestAccess(for: .audio) else {
          throw NSError(domain: "skid", code: 1, userInfo: [
            NSLocalizedDescriptionKey: "microphone access is off. allow it in macos privacy settings."])
        }
        let recorder = try AVAudioRecorder(url: file, settings: [
          AVFormatIDKey: kAudioFormatLinearPCM, AVSampleRateKey: 16000,
          AVNumberOfChannelsKey: 1, AVLinearPCMBitDepthKey: 16])
        guard recorder.record(forDuration: 300) else {
          throw NSError(domain: "skid", code: 2, userInfo: [
            NSLocalizedDescriptionKey: "the microphone could not start."])
        }
        FileHandle.standardOutput.write(Data("{\"recording\":true}\n".utf8))
        var input = pollfd(fd: STDIN_FILENO, events: Int16(POLLIN), revents: 0)
        let ready = poll(&input, 1, 300_000)
        recorder.stop()
        guard ready == 0 || (ready > 0 && readLine() == "finish") else { return }
        text = try await AppleSpeechEngine.transcribe(locale, file: file)
      default:
        exit(64)
      }
      try writeResult(text: text)
    } catch {
      do { try writeResult(error: error.localizedDescription) } catch { exit(1) }
    }
  }

  private static func writeResult(text: String = "", error: String = "") throws {
    FileHandle.standardOutput.write(try JSONEncoder().encode(["text": text, "error": error]))
  }
}
