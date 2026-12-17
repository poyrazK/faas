# Guides by stack

Find the guide for the language, framework or kind of app you are deploying.
Each guide shows what to change in your project and the commands to deploy
it. Where a guide has an example repository, you can clone it and deploy it
as it is, or start from it as a template.

Every app on Gregale follows the same few rules: listen on `0.0.0.0` and the
port in `PORT`, keep state in a database or object storage, and answer a
health path such as `/healthz`. [Deploy a web framework](frameworks.md)
covers them once for every stack.

## By language and framework

### JavaScript and TypeScript

| Stack | Guide | Example repository |
| --- | --- | --- |
| Express | [Deploy an Express app](deploy-express.md) | [express-postgres](https://github.com/gregale-dev/express-postgres) |
| Fastify | [Deploy an Express app](deploy-express.md) | [fastify-postgres](https://github.com/gregale-dev/fastify-postgres) |
| Hono on Node | [Deploy an Express app](deploy-express.md) | [hono-node-postgres](https://github.com/gregale-dev/hono-node-postgres) |
| NestJS | [Deploy a NestJS app](deploy-nestjs.md) | [nestjs-postgres](https://github.com/gregale-dev/nestjs-postgres) |
| Next.js | [Deploy a Next.js app](deploy-nextjs.md) | [nextjs-postgres-starter](https://github.com/gregale-dev/nextjs-postgres-starter) |
| Nuxt | [Deploy a Nuxt app](deploy-nuxt.md) | [nuxt-postgres](https://github.com/gregale-dev/nuxt-postgres) |
| Astro | [Deploy an Astro site](deploy-astro.md) | [astro-node-starter](https://github.com/gregale-dev/astro-node-starter) |
| React Router (framework mode) | [Deploy a web framework](frameworks.md) | [react-router-postgres](https://github.com/gregale-dev/react-router-postgres) |
| SvelteKit | [Deploy a SvelteKit app](deploy-sveltekit.md) | [sveltekit-postgres](https://github.com/gregale-dev/sveltekit-postgres) |
| Bun | [Deploy a Bun app](deploy-bun.md) | [bun-hono-postgres-starter](https://github.com/gregale-dev/bun-hono-postgres-starter) |
| Deno | [Container compatibility](container-compatibility.md) | [deno-postgres](https://github.com/gregale-dev/deno-postgres) |

### Python

| Stack | Guide | Example repository |
| --- | --- | --- |
| FastAPI | [Deploy a FastAPI app](deploy-fastapi.md) | [fastapi-postgres](https://github.com/gregale-dev/fastapi-postgres), [fastapi-postgres-jobs](https://github.com/gregale-dev/fastapi-postgres-jobs) |
| Django | [Deploy a Django app](deploy-django.md) | [django-postgres](https://github.com/gregale-dev/django-postgres) |
| Flask | [Deploy a Flask app](deploy-flask.md) | [flask-postgres](https://github.com/gregale-dev/flask-postgres) |
| AI agent behind an HTTP API | [Deploy an AI agent API](deploy-ai-agent.md) | [ai-agent-api](https://github.com/gregale-dev/ai-agent-api) |
| Streamlit | [Host a Streamlit app without sleeping](https://gregale.dev/articles/host-streamlit-app-without-sleeping) | [streamlit-dashboard](https://github.com/gregale-dev/streamlit-dashboard) |
| Gradio | [Deploy a web framework](frameworks.md) | [gradio-digits](https://github.com/gregale-dev/gradio-digits) |

### Other languages

| Stack | Guide | Starter |
| --- | --- | --- |
| Go (`net/http`, Gin) | [Deploy a Go app](deploy-go.md) | [go-postgres](https://github.com/gregale-dev/go-postgres) |
| Rust (Axum, Actix Web) | [Deploy a Rust app](deploy-rust.md) | [rust-axum-postgres](https://github.com/gregale-dev/rust-axum-postgres) |
| PHP (Laravel) | [Deploy a Laravel app](deploy-laravel.md) | [laravel-postgres](https://github.com/gregale-dev/laravel-postgres) |
| Java (Spring Boot) | [Deploy a Spring Boot app](deploy-spring-boot.md) | [spring-boot-postgres](https://github.com/gregale-dev/spring-boot-postgres) |
| Kotlin (Ktor) | [Deploy a Spring Boot app](deploy-spring-boot.md) (same JVM setup) | [ktor-postgres](https://github.com/gregale-dev/ktor-postgres) |
| C# (ASP.NET Core) | [Deploy an ASP.NET Core API with PostgreSQL](https://gregale.dev/docs/deploy-aspnet-core-postgres) | [aspnet-postgres](https://github.com/gregale-dev/aspnet-postgres), [Starter ZIP](https://gregale.dev/examples/aspnet-core-postgres.zip) |
| Elixir (Phoenix) | [Deploy a Phoenix app](deploy-phoenix.md) | [phoenix-postgres](https://github.com/gregale-dev/phoenix-postgres) |
| Ruby on Rails | [Deploy Rails with PostgreSQL](https://gregale.dev/articles/deploy-rails-postgres) | [rails-postgres](https://github.com/gregale-dev/rails-postgres) |
| Anything with a `Dockerfile` | [Container compatibility](container-compatibility.md) | |

Gregale builds Node, Python and Go from source with no `Dockerfile`. Every
other language deploys from a `Dockerfile` in the project root, and each
guide above includes one that works.

## By kind of app

| You are building | Start here | Example repository |
| --- | --- | --- |
| A REST or JSON API | [Deploy a web framework](frameworks.md) | |
| An API with a background worker | [Workers](workers.md) | [node-api-worker](https://github.com/gregale-dev/node-api-worker) |
| Background jobs and queues | [Jobs](jobs.md) | [fastapi-postgres-jobs](https://github.com/gregale-dev/fastapi-postgres-jobs) |
| Scheduled tasks | [Cron jobs](crons.md) | [python-cron-postgres](https://github.com/gregale-dev/python-cron-postgres) |
| Multi-step workflows that wait for events | [Code workflows](code-workflows.md) | [workflow-onboarding-node](https://github.com/gregale-dev/workflow-onboarding-node) |
| A cache or rate limiter with Redis | [Managed Redis](redis.md) | [redis-cache-node](https://github.com/gregale-dev/redis-cache-node) |
| File uploads | [Object storage](object-storage.md) | [fastapi-s3-uploads](https://github.com/gregale-dev/fastapi-s3-uploads) |
| Processing uploaded files | [Run code when a file is uploaded](object-storage-upload-triggers.md) | [image-thumbnails-python](https://github.com/gregale-dev/image-thumbnails-python) |
| A Docker Compose project | [Multi-service apps](multi-service-apps.md) | [node-api-worker](https://github.com/gregale-dev/node-api-worker) |
| An existing container image | [Container compatibility](container-compatibility.md) | |
| A remote MCP server | [Host an MCP server](mcp-hosting.md) | [mcp-server-node](https://github.com/gregale-dev/mcp-server-node), [mcp-server-python](https://github.com/gregale-dev/mcp-server-python), [mcp-server-go](https://github.com/gregale-dev/mcp-server-go), [mcp-server-typescript-oauth](https://github.com/gregale-dev/mcp-server-typescript-oauth) |
| An AI agent or LLM app | [Deploy an AI agent API](deploy-ai-agent.md) | [ai-agent-api](https://github.com/gregale-dev/ai-agent-api) |
| LLM calls with per-user budgets | [AI gateway](ai-gateway.md) | [ai-gateway-chat-node](https://github.com/gregale-dev/ai-gateway-chat-node) |
| Webhook receivers | [Inbound webhooks](inbound-webhooks.md) | [durable-stripe-webhooks](https://github.com/gregale-dev/durable-stripe-webhooks) |
| WebSockets or Server-Sent Events | [Managed realtime](realtime.md) | [scale-to-zero-websockets](https://github.com/gregale-dev/scale-to-zero-websockets) |
| A Discord bot | [Discord interactions endpoint](https://gregale.dev/articles/discord-bot-interactions-endpoint-serverless) | [discord-bot-interactions](https://github.com/gregale-dev/discord-bot-interactions) |
| A Telegram bot | [Telegram bot webhook](https://gregale.dev/articles/telegram-bot-webhook-scale-to-zero) | [telegram-bot-webhook](https://github.com/gregale-dev/telegram-bot-webhook) |
| A Slack app | [Slack Bolt in HTTP mode](https://gregale.dev/articles/slack-bolt-http-mode-scale-to-zero) | [slack-bolt-http](https://github.com/gregale-dev/slack-bolt-http) |
| Rate limits and bot protection | [Edge rules](edge-rules.md) | [edge-waf-rate-limit-starter](https://github.com/gregale-dev/edge-waf-rate-limit-starter) |

## Moving from another platform

- [Migrate from Heroku](migrate-from-heroku.md)
- [Migrate from Render](migrate-from-render.md)
- [Migrate from Railway](migrate-from-railway.md)
- [Migrate from Fly.io](migrate-from-fly.md)

## Your stack is not listed

If it runs on Linux and serves HTTP, it runs on Gregale. Write a
`Dockerfile` that starts the server on `0.0.0.0:$PORT`, then check it before
anything is uploaded:

```bash
gregale deploy --dry-run
```

See [Container compatibility](container-compatibility.md) for what an image
needs, and [Troubleshoot deploys](troubleshooting.md) if the first
deploy fails.
