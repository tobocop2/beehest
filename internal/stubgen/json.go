package stubgen

// jsonStub is the stub of the json module of the Starlark library. Its functions are the members of the module that the engine predeclares.
const jsonStub = `def encode(x) -> str:
    """Return the JSON text of the value x."""
    pass


def encode_indent(x, *, prefix: str = "", indent: str = "\t") -> str:
    """Return the indented JSON text of the value x."""
    pass


def decode(x: str, default=None):
    """Return the value that the JSON text x denotes, or default when x is not valid JSON.

    Args:
        x: the JSON text.
        default: the value to return when x is not valid JSON. With no default, the call fails.
    """
    pass


def indent(str: str, *, prefix: str = "", indent: str = "\t") -> str:
    """Return the indented form of the JSON text."""
    pass
`
