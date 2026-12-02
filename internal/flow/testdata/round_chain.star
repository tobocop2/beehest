def main(item):
    """A round that ends each pass with next_pass, and stops after every third pass: a run of the round item starts the chain again."""
    p = round_pass()
    if p.number > 0 and p.number % 3 == 0:
        return None

    next_pass(seen = p.seen + 1)
