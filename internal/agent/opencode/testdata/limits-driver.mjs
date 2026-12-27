// This program loads the plugin of beehest as OpenCode does, gives it one input, and prints what the plugin did.
// Arguments: the plugin file, the input kind, and the input as JSON. The kinds are:
//   retry: the event of the retry hook of OpenCode 2.x
//   event: an event of OpenCode 1.x
//   answer: the status and the headers of an answer of the provider, which OpenCode 1.x reads through fetch
import { pathToFileURL } from "node:url"

const [, , file, kind, json] = process.argv
const input = JSON.parse(json)

// The clock stands still, so the wait up to the time of an event is exact.
Date.now = () => 1_000_000
globalThis.fetch = async () => new Response("the words of the provider", input)

const { default: plugin } = await import(pathToFileURL(file).href)

if (kind === "retry") {
  const hooks = {}
  await plugin.setup({ session: { hook: async (name, run) => { hooks[name] = run } } })
  await hooks.retry(input)
  console.log(JSON.stringify(input.decision))
} else {
  const session = {
    get: async ({ path }) => ({ data: path.id === "ses_child" ? { id: path.id, parentID: "ses_main" } : { id: path.id } }),
    abort: async ({ path }) => console.log("aborted " + path.id),
  }
  const hooks = await plugin.server({ client: { session } })
  if (kind === "event") {
    await hooks.event({ event: input })
  } else {
    const answer = await fetch("http://provider.test")
    const waits = ["retry-after-ms", "retry-after"].filter((name) => answer.headers.has(name))
    console.log([answer.status, await answer.text(), answer.headers.get("x-kept"), ...waits].join(" | "))
  }
}
