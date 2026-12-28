# Test data for the modelpack package

- `blind-controller-1.0.0.pack.json` and `manifest.json`: byte-for-byte copies of `model/packs/blind-controller-1.0.0.pack.json` and `model/manifest.json` from
  github.com/zodagent/zod-blind-controller (copied from commit 92a20b4; the pack file's SHA-256 is `6003b1499a49d9d78a9fc174f9cc39fe1220b1fef67a8d7e039725cc24ddd28e`, which the manifest
  lists, and a test pins). They stand in for the repository so that no test touches the network. A new published pack is a new file here, never an edit.
- `crosscheck.json`: made by the REFERENCE implementation (JavaScript) so that the Go port is compared with it, not with itself: 518 numbers with the text the reference writes for each
  (`toFixed`, including exact binary ties, where Go's `strconv.FormatFloat` differs), 100 random observations with the exact logits and order the reference gives, and the protocol hash of
  each sensory variant. Remake it with `bun gen-crosscheck.mjs /path/to/zod-blind-controller > crosscheck.json` (deterministic; the tests do not need JavaScript).
