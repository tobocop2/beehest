# A round that runs as a chain of short passes. Run it for the round item round/<base>.
# Each pass reads what the pass before it carried, waits for the open runs of the round, and asks for the next pass until PASSES passes ran.

PASSES = 3

def main(item):
    p = round_pass(name = "read")
    if p.runs:
        gather(p.runs, failure = "return", name = "open")
    if p.number < PASSES:
        next_pass(
            held = p.held,
            seen = p.seen + 1,
            acked = p.acked,
            posted = p.posted + ["pass %d of round %d" % (p.number, p.round)],
            name = "next",
        )
