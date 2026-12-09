# An item that deploys to a shared staging area. One run of the project at a time holds the lease "staging".
# The lease stays with the run across the deploy and the smoke test, and a second run waits for it.

LEASE_WAIT = "30m"

def main(item):
    got = lease_take(lease = "staging", timeout = LEASE_WAIT, name = "staging")
    if not got.acquired:
        fail("REFUSE: the staging lease stayed with another run for " + LEASE_WAIT + ". Run beehest resume " + item.id + " when the other run is done.")

    command(name = "deploy", run = ["deploy-staging", item.id])
    command(name = "smoke", run = ["smoke-staging", item.id])

    lease_release(lease = "staging", name = "staging")
