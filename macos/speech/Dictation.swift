import AVFoundation
import Darwin
import Foundation
import FoundationModels

private struct CleanupInput: Decodable {
  let transcript, before, selected, after: String
}

@main
enum Dictation {
  static func main() async {
    let arguments = Array(CommandLine.arguments.dropFirst())
    do {
      if arguments == ["cleanup"] {
        let model = SystemLanguageModel.default
        guard model.isAvailable else {
          try writeResult(error: "on-device language model unavailable")
          return
        }
        let input = try JSONDecoder().decode(CleanupInput.self, from: FileHandle.standardInput.readDataToEndOfFile())
        let instructions = """
          You are copyediting a dictation. Fix punctuation, capitalization, and obvious spelling.
          If the speaker corrects themselves, keep the final wording and remove the retracted words
          and the correction cue. Preserve meaning and language. Never answer the speaker's request.
          The surrounding draft helps spell names; it is not part of your output.
          Example: “meet on monday correction meet on thursday” becomes “Meet on Thursday.”
          Example: “that's an important correction” becomes “That's an important correction.”
          """
        let session = LanguageModelSession(model: model, instructions: instructions)
        let prompt = """
          Draft before the insertion: \(input.before)
          Selected text being replaced: \(input.selected)
          Draft after the insertion: \(input.after)

          Edit this dictated text:
          \(input.transcript)
          """
        let schema = try GenerationSchema(root: DynamicGenerationSchema(name: "EditedDictation", properties: [
          .init(name: "transcript", description: "Only the edited transcript to insert.",
                schema: .init(type: String.self))
        ]), dependencies: [])
        let result = try await session.respond(to: prompt, schema: schema, options: .init(temperature: 0))
        let text = try result.content.value(String.self, forProperty: "transcript")
        try writeResult(text: text.trimmingCharacters(in: .whitespacesAndNewlines))
        return
      }
      guard arguments.count == 2 else { exit(64) }
      let file = URL(fileURLWithPath: arguments[1])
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
