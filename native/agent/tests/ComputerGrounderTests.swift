import Foundation

@main
struct ComputerGrounderTests {
    static func main() {
        let response = #"{"x":250,"y":750}"#
        let interior = ComputerGrounder.normalizedPoint(response)
        precondition(interior?.x == 0.25 && interior?.y == 0.75)
        let edge = ComputerGrounder.normalizedPoint(#"{"x":0,"y":1000}"#)
        precondition(edge?.x == 0 && edge?.y == 1)
        for invalid in [#"{"x":250.2,"y":750}"#, #"{"x":-1,"y":750}"#, #"{"x":0,"y":1001}"#,
                        #"{"x":true,"y":500}"#, #"{"x":10,"y":10,"action":"click"}"#, "Click at " + response, "null"] {
            precondition(ComputerGrounder.normalizedPoint(invalid) == nil)
        }
        let mlxResponse = Data(#"{"choices":[{"message":{"content":null,"reasoning_content":"{\"x\":250,\"y\":750}"}}]}"#.utf8)
        let mlxPoint = ComputerGrounder.responsePoint(mlxResponse, isLocal: true)
        precondition(mlxPoint?.x == 0.25 && mlxPoint?.y == 0.75)
        precondition(ComputerGrounder.responsePoint(mlxResponse, isLocal: false) == nil)
        let prose = Data(#"{"choices":[{"message":{"reasoning":"I would click near the center"}}]}"#.utf8)
        precondition(ComputerGrounder.responsePoint(prose, isLocal: true) == nil)

        let environment = [
            "HARNESSLY_GROUNDING_LOCAL_URL": "http://127.0.0.1:8765/",
            "HARNESSLY_GROUNDING_REMOTE_URL": "https://example.com/v1",
        ]
        let grounder = ComputerGrounder(environment: environment)
        precondition(grounder.local?.url.absoluteString == "http://127.0.0.1:8765/v1/chat/completions")
        precondition(grounder.remote?.url.absoluteString == "https://example.com/v1/chat/completions")
        for value in ["file:///tmp/grounder", "http://example.com", "http://localhost:8765", "http://user@127.0.0.1:8765",
                      "http://127.0.0.1:8765/?redirect=example.com", "https://example.com"] {
            precondition(ComputerGrounder.endpoint(value, model: "test-model", key: nil, local: true) == nil)
        }
        precondition(ComputerGrounder.endpoint("http://example.com/v1", model: "test-model", key: nil, local: false) == nil)
        print("PASS strict grounding output, loopback isolation and HTTPS-only remote configuration")
    }
}
