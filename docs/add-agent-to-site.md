# Add your agent to a website, app, Slack or Discord

`gregale agent create` prints one line that puts your agent on a site
([Put an agent on your website](deploy-ai-agent.md#put-an-agent-on-your-website)).
This page says where that line goes in common site builders, and how to use the
agent in React, Next.js, desktop and mobile apps, Slack, Discord and other AI
apps.

```html
<script src="https://<your-app-url>/agent.js" data-label="Ask us" defer></script>
```

Two things apply everywhere:

- **Name the site.** The chat shows an empty frame on a site that is not in
  `allowed_origins` in `agent.json`. `gregale agent create --site` adds it. If
  your site answers with and without `www`, or on a builder's own domain while
  you try it out, add each address and deploy the agent again.
- **One line for the whole site.** Put it in the footer that every page shares,
  just before `</body>`.

## WordPress

1. Install a plugin that adds code to every page, such as **WPCode**.
2. Open **Code Snippets → Header & Footer**.
3. Paste the line into the **Footer** box and save.

If a speed plugin combines or delays scripts, exclude `agent.js` from it: the
script finds your agent by its own address. On WordPress.com, your plan must
allow plugins.

## Shopify

1. Open **Online Store → Themes**, then **Edit code** in your theme's menu.
2. Open `layout/theme.liquid` and paste the line just above the last `</body>`.
3. Save.

Copy the theme first. Checkout pages do not use the theme, so the agent is not
shown there. Name both your own domain and `https://<shop>.myshopify.com` if you
use both.

## Webflow

1. Open **Site settings → Custom code**.
2. Paste the line into **Footer code** and save.
3. Publish the site.

Custom code needs a paid Site or Workspace plan. Add your `webflow.io` address
to `allowed_origins` to try it there first.

## Framer

1. Open the site's settings and choose **Custom Code**.
2. Add the line for all pages, at the **end of the `<body>` tag**.
3. Publish the site.

## Squarespace

1. Open the **Code Injection** panel.
2. Paste the line into **Footer** and save.

Code injection is part of the Core, Plus and Advanced plans, and of some older
ones.

## Wix

1. In the dashboard, open **Settings → Custom Code** and choose **Add Custom
   Code**.
2. Paste the line, apply it to all pages, and place it in **Body - end**.

The site must be published on a domain of your own.

## Google Tag Manager and other script loaders

Some loaders drop `data-` attributes. This form keeps them:

```html
<script>
  const s = document.createElement("script");
  s.src = "https://<your-app-url>/agent.js";
  s.dataset.label = "Ask us";
  document.head.append(s);
</script>
```

## React

```bash
npm install @gregale/sdk-node
```

```jsx
import { GregaleAgent, useAgentTool } from "@gregale/sdk-node/agent/react";

export function App({ user }) {
  return (
    <>
      <Cart />
      <GregaleAgent
        src="https://<your-app-url>"
        label="Ask us"
        userId={user?.id}
        userToken={() => fetch("/agent-token").then((r) => r.text())}
      />
    </>
  );
}
```

The button is on the page while the component is mounted. Leave out `userId` and
`userToken` if your visitors do not sign in; the README in your agent's
directory shows the `/agent-token` route.

`useAgentTool` lets the agent use a component while it is on the page:

```jsx
function Cart() {
  const [items, setItems] = useState([]);
  useAgentTool(
    "add_to_cart",
    {
      description: "Add a product to the visitor's cart.",
      title: "Add to cart",
      input: { sku: "The product's SKU" },
    },
    ({ sku }) => {
      setItems((old) => [...old, sku]);
      return "Added.";
    },
  );
  return <p>{items.length} in your cart</p>;
}
```

The visitor allows each call. Set `readOnly: true` for a tool that changes
nothing. `openAgent()` and `closeAgent()` open and close the chat from a button of
your own.

## Next.js

Put the component in the root layout, so the chat stays open while visitors
move between pages:

```jsx
// app/layout.jsx
import { GregaleAgent } from "@gregale/sdk-node/agent/react";

export default function RootLayout({ children }) {
  return (
    <html lang="en">
      <body>
        {children}
        <GregaleAgent src="https://<your-app-url>" label="Ask us" />
      </body>
    </html>
  );
}
```

A component that uses `useAgentTool` or passes `userToken` needs `"use client"`
at the top of its file.

## Desktop and mobile apps

Open the agent's URL in a webview: it is a full chat page.

- **Electron:** `new BrowserWindow().loadURL("https://<your-app-url>")`.
- **Tauri:** a window whose `url` is `https://<your-app-url>`.
- **iOS:** a `WKWebView` that loads the URL.
- **Android:** a `WebView` with JavaScript and DOM storage turned on.

For a chat screen of your own, call the agent's HTTP route instead: see "Build
your own interface" in the README in your agent's directory.

## Slack

In the agent's directory, run:

```bash
gregale agent connect slack
```

1. Open the link it prints, choose your workspace and press **Create**. The
   name, permissions and address are filled in.
2. Press **Install to Workspace**.
3. Paste the **Signing Secret** (under **Basic Information**) and the **Bot User
   OAuth Token** (under **OAuth & Permissions**) into the command. It stores both
   as secrets of your app.

Then type `/invite @YourAgent` in a channel and ask `@YourAgent what do you
know?`, or write to it directly. The agent reads the thread it is asked in, so a
thread is one conversation. It answers only when mentioned, and it never
notifies a channel.

If it stays silent, open **Event Subscriptions** in the Slack app and press
**Verify** or **Retry** next to the Request URL.

In a script, set `SLACK_SIGNING_SECRET` and `SLACK_BOT_TOKEN` first.

## Discord

```bash
gregale agent connect discord
```

1. Create an app in Discord's developer portal, at the link it prints.
2. Open **Bot**, press **Reset Token** and paste the token into the command. It is
   used once and not stored.
3. Open the link the command prints at the end and add the app to your server.

People then write `/ask` and a question in any channel. Each `/ask` stands alone:
the agent does not see the messages around it. In a script, set
`DISCORD_BOT_TOKEN` first.

## Claude, ChatGPT, Cursor and other AI apps

```bash
gregale agent connect mcp
```

This deploys the agent with an MCP address, `https://<your-app-url>/mcp`. Anyone who
adds it to an AI app can search and read what your agent knows, from there:

- **Claude and ChatGPT:** add a custom connector with that address and no sign-in.
  Your plan or workspace must allow custom connectors.
- **Claude Code:** `claude mcp add --transport http support https://<your-app-url>/mcp`
- **Cursor and others:** `{"mcpServers": {"support": {"url": "https://<your-app-url>/mcp"}}}`

The AI app uses its own model, so this costs you no model calls. **Anyone with
the address can read everything in `knowledge/`.** To offer a function from
`tools.js` too, add `public: true` to it and check its input. An error it
throws reaches them without its message.

The README in your agent's directory says how to disconnect each one.

## Hand a chat over to a person

```bash
gregale agent connect handoff
```

When the agent cannot help, or a visitor asks for a person, it asks for their
email address and, once they allow it, sends you the chat. It goes to your
account's email address, and your reply goes to the visitor. For a Slack
channel, connect Slack first and add `--to '#support'`. For another address, add
`--to` and a `--from` on a domain you verified for [email](email.md).

With Slack, your team can answer in the visitor's chat:

```bash
gregale agent connect handoff --to '#support' --live
```

Reply in the thread and the visitor reads it in the chat. The agent stays quiet
until someone writes `!agent` in the thread or the visitor goes back to the
assistant. A line that starts with `//` stays in Slack.

## See what it could not answer

```bash
gregale agent connect questions
gregale agent questions
```

The first command makes the agent save what visitors ask on your site. It is
off until you run it, the chat tells visitors while it is on, and everything is
deleted before it is 30 days old. The second command lists the questions the
agent could not answer, so you can add the answers to `knowledge/` and deploy.
It needs a paid plan, because the questions are kept in a
[bucket](object-storage.md).

## Let it book, cancel or refund

Give a tool in the agent's `tools.js` `approve: true`. The chat then shows the
visitor what it is about to do, and the tool runs only after they press
**Allow**. The agent's `README.md` has an example.

## When it does not show on your site

| What you see | What to do |
|---|---|
| No button | Check that the page's HTML contains the line. If the site sends a Content-Security-Policy, allow the agent's URL in `script-src` and `frame-src`. |
| An empty frame | Add the exact address in the browser's address bar, such as `https://www.example.com`, to `allowed_origins` and deploy the agent. |
| "I've reached my limit for now" | A spending cap or limit was reached: `gregale ai users <integration-id>` shows who used how much. |
