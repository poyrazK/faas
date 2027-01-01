# Change your agent without a deploy

Change what your website's agent says and looks like while it runs. Visitors
get the change within seconds.

```bash
gregale agent settings set --greeting "Hi! Ask me about our boats."
gregale agent settings get
```

Run these in the agent's directory, or name the agent with `--app`.

## What you can change

| Setting | Flag |
|---|---|
| Name in the chat | `--name` |
| First line in the chat | `--greeting` |
| Color of the chat | `--color "#1f6feb"` |
| What the agent is told | `--instructions` or `--instructions-file` |
| Claude model | `--model` |
| Sites that may show the chat | `--site`, once for each; it replaces the list |
| Answers to common questions | `--answers-file` |

These settings come before `agent.json` and `agent.md`, also after a deploy. To
use the files again, clear a setting:

```bash
gregale agent settings set --clear color
```

Tools you wrote, limits, Slack and Discord stay in the agent's files. To let the
agent use a service without code, see
[Connect your agent to your tools](web-agent-tools.md).

If your page's script tag has `data-color`, the button keeps that color. Remove
`data-color` to let it follow the setting; browsers may show the old color for
five minutes.

## Give it answers

Write the answers to questions you get often in a file:

```json
[
  {"question": "Do you ship abroad?", "answer": "Yes, to all of Europe, in five days."}
]
```

```bash
gregale agent settings set --answers-file answers.json
```

The agent gives these answers when a visitor asks in any words. The file
replaces the earlier list.

## Refresh your website's pages

```bash
gregale agent settings import https://www.example.com
```

Gregale reads up to 100 public pages and the agent answers from them at once.
Run it without an address to read the same site again. It obeys `robots.txt`
and does not run JavaScript. You can read your sites 20 times an hour.

## Try a change first

[Ask your agent test questions](web-agent-tests.md) with new settings before
visitors get them.

## Go back

```bash
gregale agent settings history
gregale agent settings restore 3
```

The last 50 states are kept.

## If nothing changes

`gregale agent settings get` says whether the agent has read your change. An
agent sleeps until a visitor comes, and reads the settings then. If you created
the agent before this feature, update it once:

```bash
gregale agent update
gregale deploy --rollout immediate
```

If Gregale deployed the agent itself, from your website's address, run
`gregale agent update --app NAME` instead. It has no files on your machine.

## Create an agent over the API

`POST /v1/web-agents` creates and deploys an agent from your website's address.
Use an API key with the `deploy:write` scope.

```bash
curl https://api.gregale.dev/v1/web-agents \
  -H "Authorization: Bearer $GREGALE_TOKEN" -H "Content-Type: application/json" \
  -d "{\"site\": \"https://www.example.com\", \"anthropic_key\": \"$ANTHROPIC_API_KEY\"}"
```

| Field | Meaning |
|---|---|
| `site` | Your website. It may show the chat, and its pages are read. |
| `anthropic_key` or `integration_id` | A new key, which Gregale seals, or an Anthropic integration you have. |
| `key_later` | `true` creates the agent without a key. The answer has `needs_key`; ask for the key with `key-requests`. |
| `name` | The app's name. Without it, one is made from the address. |
| `settings` | Any of `name`, `greeting`, `color`, `instructions`, `model`, `allowed_origins`, `answers`. |
| `daily_cost_limit_millicents` | What the agent may spend a day. The default is 500000, which is $5. |
| `visitor_daily_token_limit` | Tokens for one visitor a day. The default is 200000. |
| `skip_site` | `true` leaves the pages unread. |

The answer has the `script_tag` for your site. The first build takes a minute or
two. If the call breaks off, send it again: it continues where it stopped.

| Call | What it does |
|---|---|
| `GET /v1/apps/{app}/web-agent` | The settings, and in `seen_revision` which of them the agent has read |
| `PATCH /v1/apps/{app}/web-agent` | Changes the settings you send; an empty one goes back to the files |
| `GET /v1/apps/{app}/web-agent/versions` | Earlier settings |
| `POST /v1/apps/{app}/web-agent/versions/{revision}/restore` | Goes back to one |
| `POST /v1/apps/{app}/web-agent/site` | Reads the website again, or the one in `url` |
| `DELETE /v1/apps/{app}/web-agent/site` | Deletes the pages |
| `GET /v1/apps/{app}/web-agent/site/pages` | Lists the pages |
| `POST /v1/apps/{app}/web-agent/key-requests` | Opens a one-time page on which you enter the Anthropic key; send a `reason` to show there |
| `POST /v1/apps/{app}/web-agent/update` | Deploys the newest agent code, if Gregale made the last deployment |
