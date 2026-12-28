# Two runners that call a model on this machine through LiteLLM on port 4000. Copy this file to <config folder>/runners.star.
# `base_url` is the address of the model server. `api_key_env` names the variable of beehest that holds its key; write no key in this file.
# Codex takes the address with /v1. Gemini takes it without.

runner(
    name = "codex-local",
    agent = "codex",
    config_dir = "~/.config/beehest-local-model/codex",
    base_url = "http://127.0.0.1:4000/v1",
    api_key_env = "LOCAL_MODEL_KEY",
)

runner(
    name = "gemini-local",
    agent = "gemini",
    config_dir = "~/.config/beehest-local-model/gemini",
    base_url = "http://127.0.0.1:4000",
    api_key_env = "LOCAL_MODEL_KEY",
)
