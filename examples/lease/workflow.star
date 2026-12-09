# An item that deploys to a shared staging area. One run of the project at a time holds the lease "staging".
# The lease stays with the run across the deploy and the smoke test, and a second run waits for it.

LEASE_WAIT = "30m"

def main(item):
    got = lease_take(lease = "staging", timeout = LEASE_WAIT, name = "staging")
    if not got.acquired:
        fail("REFUSE: the staging lease stayed with another run for " + LEASE_WAIT + ". Wait for the other run to end. A plain beehest resume replays this stop. To start the item again, run beehest resume " + item.id + ", then beehest cancel " + item.id + ", then beehest run " + item.id + ".")

    command(name = "deploy", run = ["deploy-staging", item.id])
    command(name = "smoke", run = ["smoke-staging", item.id])

    lease_release(lease = "staging", name = "staging")
