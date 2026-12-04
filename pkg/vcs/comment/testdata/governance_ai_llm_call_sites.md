<h3>💰 Infracost report</h3>

Consider fixing this issue, it doesn't align with your company's FinOps policies & the Well-Architected Framework. **Add a PR comment with `@infracost help` to see how you can dismiss or snooze issues and unblock your PR.**

<table>
  <tr><td colspan="2" width="1000px">AI policies</td></tr>
<tr><td colspan="2" title="Blocking failure">
<details >
<summary>
<b>❌ Deprecated models</b>
</summary><br/>

Flags LLM calls to a model that's deprecated or retired.
</details>
</td></tr>
<tr><td></td><td>

resource [`app/chat.py:12`](https://github.com/my-org/my-repo/blob/def456/app/chat.py#L12)
  * `gpt-4-0613` is retired. Use `gpt-4.1` instead.

in project `app`
</td></tr>

</table>

**🤖 This pull request adds or changes 1 LLM call site**

| Call site | Change | Model | Provider | Channel |
| --- | --- | --- | --- | --- |
| [`app/chat.py:12`](https://github.com/my-org/my-repo/blob/def456/app/chat.py#L12) | Added | `gpt-4-0613` | `openai` | direct |

**⚠️ Infracost couldn't resolve the model of 1 LLM call site this pull request adds or changes, so it couldn't check it against your AI policies**

| Call site | Change | Model expression | Model source | Provider | Channel |
| --- | --- | --- | --- | --- | --- |
| [`app/jobs.py:7`](https://github.com/my-org/my-repo/blob/def456/app/jobs.py#L7) | Added | `os.environ["CHAT_MODEL"]` | `env:CHAT_MODEL` | `anthropic` | direct |

<sub>
  This comment will be updated when code changes.
</sub>

