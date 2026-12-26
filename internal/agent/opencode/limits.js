// beehest loads this plugin into OpenCode for each agent step. OpenCode waits by itself when a model provider names a time, for hours in 1.x and in silence.
// The plugin ends a wait of LONG_WAIT_MS or more, so the step ends with an error line, and beehest waits in its place. A shorter wait stays with OpenCode.
const longWait = LONG_WAIT_MS

export default {
  id: "beehest.limits",
  // OpenCode 1.x. It has no way to refuse a retry, so the plugin prints the error line in the form of 2.x and ends the session.
  server: async ({ client }) => ({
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
  }),
  // OpenCode 2.x prints the error line itself when it does not retry.
  setup: async (ctx) => {
    await ctx.session.hook("retry", (event) => {
      if (event.decision.retry && event.decision.delay >= longWait) event.decision = { retry: false }
    })
  },
}
