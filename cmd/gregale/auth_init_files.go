package main

import (
	"path"
	"regexp"
	"strings"
)

// The files `gregale auth init` adds to a project (ADR-1190 amendment
// "Quickstart"). Text between « and » is TypeScript only: it is kept for a
// TypeScript project and dropped for a JavaScript one. {{AUTH_URL}} is replaced
// with the Auth app's origin where a file cannot read it from the
// environment (plain HTML).

// authSDKVersion is the @gregale/auth range a wired project depends on.
const authSDKVersion = "^0.1.0"

// authPythonRequirement is the Python SDK with the Auth verifier.
const authPythonRequirement = "gregale-sdk[auth]"

// authTokenCookie mirrors the browser session's access token for Next.js
// server components and middleware.
const authTokenCookie = "gregale-auth-token"

var authTSOnly = regexp.MustCompile(`«([^»]*)»`)

// authSource renders a template for a TypeScript or JavaScript project.
func authSource(template string, typescript bool, authURL string) string {
	replacement := ""
	if typescript {
		replacement = "$1"
	}
	return strings.ReplaceAll(authTSOnly.ReplaceAllString(template, replacement), "{{AUTH_URL}}", authURL)
}

// authProjectFiles lists the files to add for a project, before any exist
// check. Paths are slash-separated and relative to the project directory.
func authProjectFiles(project authProject, authURL string) []authFile {
	ts := project.TypeScript
	ext, jsx := "js", "jsx"
	if ts {
		ext, jsx = "ts", "tsx"
	}
	file := func(name, template string) authFile {
		return authFile{Path: name, Content: authSource(template, ts, authURL)}
	}
	switch project.Framework {
	case "next":
		base := project.Base
		edge := "middleware"
		if project.NextMajor >= 16 {
			edge = "proxy"
		}
		return []authFile{
			file(path.Join(base, "lib/gregale-auth-shared."+ext), nextShared),
			file(path.Join(base, "lib/gregale-auth."+ext), nextClient),
			file(path.Join(base, "lib/gregale-auth-server."+ext), nextServer),
			file(path.Join(base, edge+"."+ext), strings.ReplaceAll(nextMiddleware, "EDGE_FUNCTION", edge)),
			file(path.Join(base, "app/sign-in/page."+jsx), nextSignIn),
			file(path.Join(base, "app/dashboard/page."+jsx), nextDashboard),
			file(path.Join(base, "app/dashboard/sign-out."+jsx), nextSignOut),
		}
	case "react":
		return []authFile{
			file("src/auth."+ext, viteClient),
			file("src/RequireAuth."+jsx, viteRequireAuth),
			file("src/UserBadge."+jsx, viteUserBadge),
		}
	case "html":
		return []authFile{file(path.Join(project.Base, "gregale-auth.js"), htmlScript)}
	case "node":
		name := "gregale-auth.mjs"
		if ts {
			name = "gregale-auth.ts"
		} else if project.ESM {
			name = "gregale-auth.js"
		}
		return []authFile{file(path.Join(project.Base, name), nodeVerifier)}
	case "python":
		source := pythonVerifier
		if project.FastAPI {
			source += pythonFastAPI
		}
		return []authFile{{Path: path.Join(project.Base, "gregale_auth.py"), Content: source}}
	}
	return nil
}

const nextShared = `// Shared by the Gregale Auth browser client, server components and middleware
// (written by gregale auth init).
export const authURL = process.env.NEXT_PUBLIC_GREGALE_AUTH_URL«!»
export const tokenCookie = '` + authTokenCookie + `'
`

const nextClient = `'use client'
// Gregale Auth in the browser (written by gregale auth init). The session is
// kept in localStorage; its access token is copied to a cookie so server
// components and middleware can tell who is signed in.
import { createAuthClient } from '@gregale/auth'
import { authURL, tokenCookie } from './gregale-auth-shared'

export const auth = createAuthClient({ url: authURL })

function mirror(token«: string | undefined», expiresAt«: number | undefined») {
  const maxAge = token && expiresAt ? Math.max(0, Math.floor(expiresAt - Date.now() / 1000)) : 0
  const secure = location.protocol === 'https:' ? '; Secure' : ''
  document.cookie = tokenCookie + '=' + (maxAge ? token : '') + '; Path=/; Max-Age=' + maxAge + '; SameSite=Lax' + secure
}

if (typeof window !== 'undefined') {
  auth.onAuthStateChange((_event, session) => mirror(session?.accessToken, session?.expiresAt))
}

/** Reads the stored session, refreshing it when it is about to expire, and copies it to the cookie. */
export async function syncSession() {
  const session = await auth.getSession().catch(() => null)
  mirror(session?.accessToken, session?.expiresAt)
  return session
}
`

const nextServer = `// Who is signed in, for server components, route handlers and server actions
// (written by gregale auth init).
import { cookies } from 'next/headers'
import { createVerifier«, type VerifiedClaims» } from '@gregale/auth/server'
import { authURL, tokenCookie } from './gregale-auth-shared'

export const verifier = createVerifier({ url: authURL })

/** The signed-in user's verified claims (claims.sub is the user ID), or null. */
export async function currentUser()«: Promise<VerifiedClaims | null>» {
  const token = (await cookies()).get(tokenCookie)?.value
  if (!token) return null
  try {
    return await verifier.verify(token)
  } catch {
    return null
  }
}
`

const nextMiddleware = `// Sends visitors without a valid session to /sign-in (written by gregale auth
// init). List the paths to protect in config.matcher.
import { NextResponse«, type NextRequest» } from 'next/server'
import { AuthError, createVerifier } from '@gregale/auth/server'
import { authURL, tokenCookie } from './lib/gregale-auth-shared'

const verifier = createVerifier({ url: authURL })

export async function EDGE_FUNCTION(request«: NextRequest») {
  const token = request.cookies.get(tokenCookie)?.value
  if (token) {
    try {
      await verifier.verify(token)
      return NextResponse.next()
    } catch (err) {
      // The Auth app's keys could not be fetched (it may be waking): sending
      // a signed-in visitor to /sign-in would only send them back here.
      if (err instanceof AuthError && err.status === 503) {
        return new Response('Sign-in is briefly unavailable; try again in a moment.', { status: 503, headers: { 'Retry-After': '5' } })
      }
      // Expired or invalid: /sign-in refreshes the session or signs in again.
    }
  }
  const signIn = new URL('/sign-in', request.url)
  signIn.searchParams.set('next', request.nextUrl.pathname + request.nextUrl.search)
  return NextResponse.redirect(signIn)
}

export const config = { matcher: ['/dashboard/:path*'] }
`

const nextSignIn = `'use client'
// Signs people in on the Auth app's hosted pages, which return here with a
// session (written by gregale auth init).
import { useEffect, useRef, useState } from 'react'
import { auth, syncSession } from '../../lib/gregale-auth'

const nextKey = 'gregale-auth-next'
const bounceKey = 'gregale-auth-bounce'

export default function SignInPage() {
  const [signInURL, setSignInURL] = useState«<string | null>»(null)
  const started = useRef(false)
  useEffect(() => {
    // Strict Mode runs effects twice in development; a second run would undo
    // the first one's bounce record.
    if (started.current) return
    started.current = true
    const next = new URLSearchParams(location.search).get('next')
    if (next && /^\/(?![\/\\])/.test(next)) sessionStorage.setItem(nextKey, next)
    void (async () => {
      const fresh = await auth.sessionFromUrl().catch(() => null)
      if (await syncSession()) {
        // A session the server refused moments ago is not sent back again, so
        // the two pages cannot redirect each other in a loop. One just
        // returned by the hosted pages is new and goes through, but only once
        // in that window: if the server refuses it too, the Sign in link shows.
        const [at, wasFresh] = (sessionStorage.getItem(bounceKey) ?? '').split(':')
        if (Date.now() - Number(at) < 10_000 && (!fresh || wasFresh === '1')) {
          sessionStorage.removeItem(bounceKey)
        } else {
          const target = sessionStorage.getItem(nextKey) ?? '/dashboard'
          sessionStorage.removeItem(nextKey)
          sessionStorage.setItem(bounceKey, Date.now() + (fresh ? ':1' : ':0'))
          location.replace(target)
          return
        }
      }
      setSignInURL(auth.hostedSignInUrl({ redirectTo: location.origin + '/sign-in' }))
    })()
  }, [])
  if (!signInURL) return null
  return (
    <main style={{ display: 'grid', placeItems: 'center', minHeight: '60vh' }}>
      <a href={signInURL}>Sign in</a>
    </main>
  )
}
`

const nextDashboard = `// An example protected page (written by gregale auth init): middleware sends
// visitors without a session to /sign-in.
import { currentUser } from '../../lib/gregale-auth-server'
import { SignOut } from './sign-out'

export default async function DashboardPage() {
  const user = await currentUser()
  return (
    <main>
      <p>Signed in as {user?.email ?? user?.phone ?? user?.sub}</p>
      <SignOut />
    </main>
  )
}
`

const nextSignOut = `'use client'
import { auth } from '../../lib/gregale-auth'

export function SignOut() {
  const signOut = async () => {
    await auth.signOut().catch(() => {})
    location.assign('/sign-in')
  }
  return <button type="button" onClick={signOut}>Sign out</button>
}
`

const viteClient = `// Gregale Auth in the browser (written by gregale auth init). Wrap the app:
//   <AuthProvider client={auth}><App /></AuthProvider>
// with AuthProvider from '@gregale/auth/react'.
import { createAuthClient } from '@gregale/auth'

export const auth = createAuthClient({ url: import.meta.env.VITE_GREGALE_AUTH_URL })
`

const viteRequireAuth = `// Shows its children only to signed-in people and sends everyone else to the
// hosted sign-in page, which returns them here (written by gregale auth init).
// Use it inside <AuthProvider client={auth}>.
import { useEffect«, type ReactNode» } from 'react'
import { useAuth } from '@gregale/auth/react'
import { auth } from './auth'

export function RequireAuth({ children }«: { children: ReactNode }») {
  const { status } = useAuth()
  useEffect(() => {
    // A second step (an authenticator app or phone) is finished on the hosted pages too.
    if (status === 'signed-out' || status === 'second-step') location.assign(auth.hostedSignInUrl({ redirectTo: location.href.split('#')[0] }))
  }, [status])
  return status === 'signed-in' ? <>{children}</> : null
}
`

const viteUserBadge = `// The signed-in user with a sign-out button, or a sign-in button (written by
// gregale auth init). Use it inside <AuthProvider client={auth}>.
import { SignedIn, SignedOut, SignInButton, SignOutButton, useUser } from '@gregale/auth/react'

export function UserBadge() {
  const user = useUser()
  return (
    <>
      <SignedIn>
        <span>{user?.email}</span> <SignOutButton />
      </SignedIn>
      <SignedOut>
        <SignInButton />
      </SignedOut>
    </>
  )
}
`

const htmlScript = `// Gregale Auth for plain pages (written by gregale auth init). Load it with
//   <script type="module" src="/gregale-auth.js"></script>
// and mark elements: data-gregale-sign-in (a link or button that opens the
// hosted sign-in page), data-gregale-sign-out, data-gregale-user (filled with
// the signed-in email address), and data-gregale-signed-in or
// data-gregale-signed-out (shown only in that state). The Auth URL is public.
import { createAuthClient } from 'https://esm.sh/@gregale/auth@0.1.0'

export const auth = createAuthClient({ url: '{{AUTH_URL}}' })

async function render() {
  const session = await auth.getSession().catch(() => null)
  const user = session ? session.user ?? await auth.getUser().catch(() => null) : null
  for (const el of document.querySelectorAll('[data-gregale-signed-in]')) el.hidden = !session
  for (const el of document.querySelectorAll('[data-gregale-signed-out]')) el.hidden = !!session
  for (const el of document.querySelectorAll('[data-gregale-user]')) el.textContent = user?.email ?? ''
}

document.addEventListener('click', async event => {
  const target = event.target instanceof Element ? event.target : null
  if (target?.closest('[data-gregale-sign-in]')) {
    event.preventDefault()
    location.assign(auth.hostedSignInUrl({ redirectTo: location.href.split('#')[0] }))
  } else if (target?.closest('[data-gregale-sign-out]')) {
    event.preventDefault()
    await auth.signOut().catch(() => {})
  }
})

auth.onAuthStateChange(() => { void render() })
await auth.sessionFromUrl().catch(() => null)
await render()
`

const nodeVerifier = `// Verifies Gregale Auth access tokens (written by gregale auth init).
// Clients send them as "Authorization: Bearer <token>"; claims.sub is the user ID.
import { AuthError, bearerToken, createVerifier«, type VerifiedClaims» } from '@gregale/auth/server'

const authURL = process.env.GREGALE_AUTH_URL
if (!authURL) throw new Error('GREGALE_AUTH_URL is not set: load the env file gregale auth init wrote (node --env-file on Node 20.6+, or import/require "dotenv/config" first in your entry file) or set it in the environment')

export const verifier = createVerifier({ url: authURL })

/**
 * The verified claims of a fetch-style Request. Throws AuthError: status 401
 * without a valid token, 503 when the Auth app's keys cannot be fetched.
 */
export async function verifyRequest(request«: Request»)«: Promise<VerifiedClaims>» {
  return verifier.verify(bearerToken(request.headers.get('authorization')))
}

/** Express or Connect middleware: sets req.user to the verified claims, or answers 401 or 503. */
export async function requireUser(req«: any», res«: any», next«: (err?: unknown) => void») {
  try {
    req.user = await verifier.verify(bearerToken(req.headers.authorization))
  } catch (err) {
    if (err instanceof AuthError) return res.status(err.status).json({ error: err.code })
    return next(err)
  }
  next()
}
`

const pythonVerifier = `"""Verifies Gregale Auth access tokens (written by gregale auth init).

Clients send them as "Authorization: Bearer <token>"; claims.subject is the user ID.
"""
from __future__ import annotations

import os

from faas_sdk.preview.auth import AuthClient, AuthUnavailableError, InvalidTokenError, NoTokenError, bearer_token

if not os.environ.get("GREGALE_AUTH_URL"):
    raise RuntimeError("GREGALE_AUTH_URL is not set: load the env file gregale auth init wrote (python-dotenv's load_dotenv(), or uvicorn --env-file for FastAPI) or set it in the environment")
auth = AuthClient(os.environ["GREGALE_AUTH_URL"])


class Unauthorized(Exception):
    """No valid token (status 401), or the Auth app's keys could not be fetched (503)."""

    def __init__(self, status: int):
        super().__init__(status)
        self.status = status


def verify_header(authorization: str | None):
    """Returns the verified claims of an Authorization header, or raises Unauthorized (Flask, Django)."""
    try:
        return auth.verify(bearer_token(authorization))
    except (NoTokenError, InvalidTokenError):
        raise Unauthorized(401) from None
    except AuthUnavailableError:
        raise Unauthorized(503) from None


async def verify_header_async(authorization: str | None):
    """The asynchronous form of verify_header."""
    try:
        return await auth.verify_async(bearer_token(authorization))
    except (NoTokenError, InvalidTokenError):
        raise Unauthorized(401) from None
    except AuthUnavailableError:
        raise Unauthorized(503) from None
`

const pythonFastAPI = `

# FastAPI: def handler(user=Depends(current_user)): ...
from fastapi import Header, HTTPException  # noqa: E402


async def current_user(authorization: str | None = Header(None)):
    try:
        return await verify_header_async(authorization)
    except Unauthorized as err:
        raise HTTPException(err.status) from None
`
