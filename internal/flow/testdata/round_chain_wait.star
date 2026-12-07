def main(item):
    """A round whose pass 1 waits for the owner, then asks for pass 2, which ends the round."""
    p = round_pass()
    if p.number == 0:
        next_pass()
        return None

    if p.number == 1:
        wait(name = "ask", question = "What now?", to = ["me"], via = 9)
        next_pass()
