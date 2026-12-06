# Copy this file to <config folder>/projects/approvals.star and change source to the git repository that holds this folder.
# The desk changes no code, and the workflows merge nothing, so the gate only has to pass. The loader still needs the test_report key.
# The extension question is answered as comments on the forge, so the project needs a forge. Set repo to the repository that holds the issue.
project(
    repo = "your-org/approvals",
    forge = "github",
    source = "~/approvals",
    base_branch = "main",
    gate = "true",
    sandbox = "on",  # the brief step reads the diff that the workflow passes and reaches no host
    test_report = "reports/*.xml",
)
