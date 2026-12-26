# Add your agent to a website or app

`gregale agent create` prints one line that puts your agent on a site
([Put an agent on your website](deploy-ai-agent.md#put-an-agent-on-your-website)).
This page says where that line goes in common site builders, and how to use the
agent in React, Next.js, desktop and mobile apps.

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

## When it does not show

| What you see | What to do |
|---|---|
| No button | Check that the page's HTML contains the line. If the site sends a Content-Security-Policy, allow the agent's URL in `script-src` and `frame-src`. |
| An empty frame | Add the exact address in the browser's address bar, such as `https://www.example.com`, to `allowed_origins` and deploy the agent. |
| "I've reached my limit for now" | A spending cap or limit was reached: `gregale ai users <integration-id>` shows who used how much. |
