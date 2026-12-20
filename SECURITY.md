# Security policy

Use [GitHub private vulnerability reporting](https://github.com/zedoCN/acp-crew/security/advisories/new) for security issues affecting the latest release. Include OS, version, expected behavior and a minimal reproduction with synthetic data. Remove keys, private paths, prompts and model output. Please keep sensitive reports out of public issues.

## Trust boundary

- Only connect trusted MCP hosts. Anyone able to call the tools can submit prompts to your configured backend, consume quota and influence its actions.
- Workers run as the server account, inherit its environment and share the configured directory. A working directory does not limit filesystem access. Use an isolated account, container or VM with limited credentials when appropriate.
- The server declines ACP permission requests by default and offers no client filesystem or terminal services. An agent may still use its own tools or existing approvals. With `-allow-once` each request offering that option is approved automatically, including future requests.
- Review agent configuration in a project before opening it. Avoid registering this bridge recursively inside its own workers. Keep MCP registrations scoped to the intended project.
- Workers may send prompts and files to providers, persist transcripts or include private information in answers, tool names and errors. The bridge drops child stderr. Treat returned data as untrusted and verify proposed changes before accepting them.
- Cancellation attempts to stop the local process tree. Detached descendants or remote jobs may survive. Already performed actions and charges remain.

## Optional inputs

Keep the operator configuration outside writable projects. Every configured endpoint can be requested by the host. Never put credentials in URLs or arguments. Register only trusted servers and avoid recursive delegation. The backend may independently load tools. Names in a result indicate a request, not successful initialization.

An attached image is sent to the selected backend. Session listings can include conversations from other clients in the same directory. Restoring or branching reuses prior context, including potentially sensitive or untrusted data. Use a dedicated working directory and account when isolation matters.
