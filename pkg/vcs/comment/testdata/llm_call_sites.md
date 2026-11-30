<h3>💰 Infracost report</h3>

This pull request is aligned with your company's FinOps policies and the Well-Architected Framework.

**🤖 This pull request adds or changes 2 LLM call sites**

| Call site | Change | Model | Provider | Channel |
| --- | --- | --- | --- | --- |
| [`app/chat.py:12`](https://github.com/my-org/my-repo/blob/def456/app/chat.py#L12) | Added | `claude-sonnet-4-5` | `anthropic` | direct |
| [`app/chat.py:40`](https://github.com/my-org/my-repo/blob/def456/app/chat.py#L40) | Changed | `gpt-4.1` (was `gpt-4o`) | `openrouter` (was `openai`) | proxy (was direct) |

**⚠️ Infracost couldn't resolve the model of 2 LLM call sites this pull request adds or changes, so it couldn't check them against your AI policies**

| Call site | Change | Model expression | Model source | Provider | Channel |
| --- | --- | --- | --- | --- | --- |
| [`app/jobs.py:7`](https://github.com/my-org/my-repo/blob/def456/app/jobs.py#L7) | Added | `os.environ["CHAT_MODEL"]` | `env:CHAT_MODEL` | `anthropic` | direct |
| [`lib/llm.py:30`](https://github.com/my-org/my-repo/blob/def456/lib/llm.py#L30) | Changed | `settings.model` (was `amazon.nova-lite-v1:0`) | `unresolved` (was `literal`) | `bedrock` | proxy |

<sub>
  This comment will be updated when code changes.
</sub>

