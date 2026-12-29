// The Zod daemon's helper for routines. A routine imports it by name:
//   import { tool, tools, log } from 'zod-daemon'
//   const tabs = await tool('browser_tabs')
// The daemon runs the routine with ZOD_DAEMON_URL and ZOD_DAEMON_TOKEN set, so the routine calls the same tools an MCP client does.
const url = process.env.ZOD_DAEMON_URL
const token = process.env.ZOD_DAEMON_TOKEN
let seq = 0

async function rpc(method, params) {
  if (!url || !token) throw new Error('not run by the Zod daemon: ZOD_DAEMON_URL and ZOD_DAEMON_TOKEN are not set')
  const res = await fetch(`${url}/mcp`, {
    method: 'POST',
    headers: { 'content-type': 'application/json', authorization: `Bearer ${token}`, 'x-zod-client': 'routine', 'x-zod-task': process.env.ZOD_TASK || '' },
    body: JSON.stringify({ jsonrpc: '2.0', id: ++seq, method, params }),
  })
  const msg = await res.json()
  if (msg.error) throw new Error(msg.error.message)
  return msg.result
}

/** The tools the daemon offers: [{ name, description, inputSchema }]. */
export async function tools() {
  return (await rpc('tools/list')).tools
}

/** Call a tool. Returns its answer (parsed when it is JSON); throws when the tool reports an error. A picture comes back as { image, mimeType }. */
export async function tool(name, args = {}) {
  const r = await rpc('tools/call', { name, arguments: args })
  const text = (r.content || []).filter((c) => c.type === 'text').map((c) => c.text).join('\n')
  if (r.isError) throw new Error(text || `${name} failed`)
  const image = (r.content || []).find((c) => c.type === 'image')
  if (image) return { image: image.data, mimeType: image.mimeType, text }
  try {
    return JSON.parse(text)
  } catch {
    return text
  }
}

/** Write a line to the routine's log (same as console.log). */
export const log = (...a) => console.log(...a)

/** The name of the task that is running. */
export const task = process.env.ZOD_TASK || ''
