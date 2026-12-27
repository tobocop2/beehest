// beehest loads this plugin into OpenCode for each agent step. OpenCode waits by itself when a model provider names a time, for hours in 1.x and in silence.
// For a limit of the provider, the plugin ends a wait of longWait milliseconds or more, so the step ends with an error line, and beehest waits in its place.
// For every other refusal, such as a server error, it shortens such a wait, so OpenCode does its few retries and then fails. A shorter wait stays as it is.
const { longWait, types, statuses } = LIMIT_RULES

const isLimit = ({ type, status }) => types.includes(type) || statuses.includes(status)

// shortWait is the longest wait between two retries of OpenCode 2.x when the provider names no time.
const shortWait = 10_000

// askedWait reads the wait of an answer as OpenCode 1.x does. It is not a number when the answer names none.
const askedWait = (headers) => {
  const exact = Number.parseFloat(headers.get("retry-after-ms"))
  if (!Number.isNaN(exact)) return exact
  const after = headers.get("retry-after")
  const seconds = Number.parseFloat(after)
  return Number.isNaN(seconds) ? Date.parse(after) - Date.now() : seconds * 1000
}

// withoutLongWait returns the answer without its long wait, unless it is a limit. OpenCode then takes its own short waits.
const withoutLongWait = (answer) => {
  if (answer.ok || isLimit(answer) || !(askedWait(answer.headers) >= longWait)) return answer
  const headers = new Headers(answer.headers)
  headers.delete("retry-after-ms")
  headers.delete("retry-after")
  return new Response(answer.body, { status: answer.status, statusText: answer.statusText, headers })
}

export default {
  id: "beehest.limits",
  // OpenCode 1.x. Its retry event has no status, so the plugin sorts the answers of the provider before OpenCode reads them: a long wait in the event is a limit.
  // 1.x has no way to refuse a retry, so the plugin prints the error line in the form of 2.x and ends the session.
  server: async ({ client }) => {
    const call = globalThis.fetch
    globalThis.fetch = Object.assign(async (...request) => withoutLongWait(await call(...request)), call)
    return {
      event: async ({ event }) => {
        if (event.type !== "session.status" || event.properties.status.type !== "retry") return
        const { sessionID, status } = event.properties
        const wait = status.next - Date.now()
        if (wait < longWait) return
        const session = await client.session.get({ path: { id: sessionID } })
        // The refusal of a subagent goes to its parent, which can still end its work.
        if (!session.data?.parentID) {
          const error = { type: "provider.rate-limit", message: status.message, retryAfterMs: wait }
          process.stdout.write(JSON.stringify({ type: "error", timestamp: Date.now(), sessionID, error }) + "\n")
        }
        await client.session.abort({ path: { id: sessionID } })
      },
    }
  },
  // OpenCode 2.x prints the error line itself when it does not retry.
  setup: async (ctx) => {
    await ctx.session.hook("retry", (event) => {
      if (!event.decision.retry || event.decision.delay < longWait) return
      event.decision = isLimit(event.error) ? { retry: false } : { retry: true, delay: shortWait }
    })
  },
}
