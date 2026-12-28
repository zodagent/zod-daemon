// Generates crosscheck.json: test data made by the REFERENCE implementation (JavaScript, github.com/zodagent/zod-blind-controller) for the Go port to reproduce.
//   bun gen-crosscheck.mjs /path/to/zod-blind-controller > crosscheck.json
// It is not run by the tests (they need no JavaScript); it is kept so the file can be remade, and says where it came from. Deterministic: a fixed pseudo-random sequence.
//  - toFixed: doubles and what the reference writes for each (`canonicalWeights`), including exact ties and tiny negatives;
//  - forward: random observations (also outside the protocol's bounds), a random legal set, the exact logits (`logitsOf`) and the decoded order (`decodeOrder`);
//  - protocolHash: the hash of each sensory variant.
import { join } from 'node:path'
import { readFileSync } from 'node:fs'

const root = process.argv[2]
const blind = join(root, 'src/client/runtime/micro/blind')
const { canonicalWeights, logitsOf, protocolHash } = await import(join(blind, 'pack.js'))
const { decodeOrder } = await import(join(blind, 'controller.js'))
const pack = JSON.parse(readFileSync(join(root, 'model/packs/blind-controller-1.0.0.pack.json'), 'utf8'))

let s = 123456789 // xorshift32: the same numbers in every run
const rnd = () => {
  s ^= s << 13
  s ^= s >>> 17
  s ^= s << 5
  return (s >>> 0) / 4294967296
}

const doubles = [0, -0, 0.0078125, -0.0078125, 0.0234375, 0.9921875, 1.0000005, 2.5e-7, -2.5e-7, 5e-7, 1.5e-6, 2.5e-6, 1e-9, -1e-9, 1000, -1000, 0.1234565, 123.4567895]
for (let i = 0; i < 400; i++) {
  const mag = 10 ** (Math.floor(rnd() * 8) - 6)
  doubles.push((rnd() * 2 - 1) * mag)
}
for (let i = 0; i < 100; i++) doubles.push(Math.round((rnd() * 2 - 1) * 128 * 1000) / 128) // k/128: seven decimals ending in 5 when k is odd, so exact ties at the 7th decimal
const toFixed = doubles.map((v) => ({ value: v, text: canonicalWeights([v]) }))

const forward = []
for (let n = 0; n < 100; n++) {
  const wide = n % 4 === 3 // every fourth: values well outside the protocol's bounds
  const observation = Array.from({ length: 48 }, () => (wide ? (rnd() * 2 - 1) * 50 : rnd() * 2 - 0.5))
  const ops = Array.from({ length: 16 }, () => rnd() < 0.5)
  if (!ops.some(Boolean)) ops[0] = true
  const legal = {
    ops,
    targets: Array.from({ length: 16 }, () => Array.from({ length: 3 }, () => rnd() < 0.6)),
    agents: Array.from({ length: 2 }, () => rnd() < 0.6),
  }
  const logits = Array.from(logitsOf(pack, observation))
  forward.push({ observation, legal, logits, order: decodeOrder(logits, legal) })
}

const hashes = {}
for (const sense of ['core', 'hist', 'full', 'oracle']) hashes[sense] = await protocolHash(sense)
console.log(JSON.stringify({ source: 'zod-blind-controller reference (pack.js, controller.js, net.js)', toFixed, forward, protocolHash: hashes }))
