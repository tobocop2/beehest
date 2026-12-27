// This program loads the plugin of beehest as OpenCode does, sends it one event, and prints what the plugin did.
// Arguments: the plugin file, the OpenCode version (1.x or 2.x), and the event as JSON.
import { pathToFileURL } from "node:url"

const [, , file, version, json] = process.argv
const event = JSON.parse(json)

// The clock stands still, so the wait up to the time of an event is exact.
Date.now = () => 1_000_000

const { default: plugin } = await import(pathToFileURL(file).href)

if (version === "2.x") {
  const hooks = {}
  await plugin.setup({ session: { hook: async (name, run) => { hooks[name] = run } } })
  await hooks.retry(event)
  console.log(JSON.stringify(event.decision))
} else {
  const session = {
    get: async ({ path }) => ({ data: path.id === "ses_child" ? { id: path.id, parentID: "ses_main" } : { id: path.id } }),
    abort: async ({ path }) => console.log("aborted " + path.id),
  }
  const hooks = await plugin.server({ client: { session } })
  await hooks.event({ event })
}
