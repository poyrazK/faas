from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.agent_git_hub_actions_trust_request import AgentGitHubActionsTrustRequest
from ...models.agent_git_hub_actions_trust_response import AgentGitHubActionsTrustResponse
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    id: str,
    *,
    body: AgentGitHubActionsTrustRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/agent-connections/{id}/github-actions".format(
            id=quote(str(id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> AgentGitHubActionsTrustResponse | Problem | None:
    if response.status_code == 200:
        response_200 = AgentGitHubActionsTrustResponse.from_dict(response.json())

        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 403:
        response_403 = Problem.from_dict(response.json())

        return response_403

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[AgentGitHubActionsTrustResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: AgentGitHubActionsTrustRequest,
) -> Response[AgentGitHubActionsTrustResponse | Problem]:
    """Let a GitHub Actions workflow run as a connected agent without a stored key.

     Keyless CI (ADR-20261211105719). Runs of one repository's workflow on
    one branch may exchange their GitHub Actions OIDC token (audience
    `gregale`) at `POST /v1/auth/oidc/exchange` with capability `agent`
    and this connection's id for an hour's `fp_run_` token. That token
    acts as the connection's agent key: its scopes, approvals, budget and
    activity apply, and revoking the connection stops it. Pull request
    runs are refused. Replaces the connection's previous trust. Needs an
    admin credential; only an agent key connection takes one.

    Args:
        id (str):
        body (AgentGitHubActionsTrustRequest): The GitHub Actions workflow and branch whose runs
            may act as an agent key connection (ADR-20261211105719).

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AgentGitHubActionsTrustResponse | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: AgentGitHubActionsTrustRequest,
) -> AgentGitHubActionsTrustResponse | Problem | None:
    """Let a GitHub Actions workflow run as a connected agent without a stored key.

     Keyless CI (ADR-20261211105719). Runs of one repository's workflow on
    one branch may exchange their GitHub Actions OIDC token (audience
    `gregale`) at `POST /v1/auth/oidc/exchange` with capability `agent`
    and this connection's id for an hour's `fp_run_` token. That token
    acts as the connection's agent key: its scopes, approvals, budget and
    activity apply, and revoking the connection stops it. Pull request
    runs are refused. Replaces the connection's previous trust. Needs an
    admin credential; only an agent key connection takes one.

    Args:
        id (str):
        body (AgentGitHubActionsTrustRequest): The GitHub Actions workflow and branch whose runs
            may act as an agent key connection (ADR-20261211105719).

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AgentGitHubActionsTrustResponse | Problem
    """

    return sync_detailed(
        id=id,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: AgentGitHubActionsTrustRequest,
) -> Response[AgentGitHubActionsTrustResponse | Problem]:
    """Let a GitHub Actions workflow run as a connected agent without a stored key.

     Keyless CI (ADR-20261211105719). Runs of one repository's workflow on
    one branch may exchange their GitHub Actions OIDC token (audience
    `gregale`) at `POST /v1/auth/oidc/exchange` with capability `agent`
    and this connection's id for an hour's `fp_run_` token. That token
    acts as the connection's agent key: its scopes, approvals, budget and
    activity apply, and revoking the connection stops it. Pull request
    runs are refused. Replaces the connection's previous trust. Needs an
    admin credential; only an agent key connection takes one.

    Args:
        id (str):
        body (AgentGitHubActionsTrustRequest): The GitHub Actions workflow and branch whose runs
            may act as an agent key connection (ADR-20261211105719).

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AgentGitHubActionsTrustResponse | Problem]
    """

    kwargs = _get_kwargs(
        id=id,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: str,
    *,
    client: AuthenticatedClient | Client,
    body: AgentGitHubActionsTrustRequest,
) -> AgentGitHubActionsTrustResponse | Problem | None:
    """Let a GitHub Actions workflow run as a connected agent without a stored key.

     Keyless CI (ADR-20261211105719). Runs of one repository's workflow on
    one branch may exchange their GitHub Actions OIDC token (audience
    `gregale`) at `POST /v1/auth/oidc/exchange` with capability `agent`
    and this connection's id for an hour's `fp_run_` token. That token
    acts as the connection's agent key: its scopes, approvals, budget and
    activity apply, and revoking the connection stops it. Pull request
    runs are refused. Replaces the connection's previous trust. Needs an
    admin credential; only an agent key connection takes one.

    Args:
        id (str):
        body (AgentGitHubActionsTrustRequest): The GitHub Actions workflow and branch whose runs
            may act as an agent key connection (ADR-20261211105719).

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AgentGitHubActionsTrustResponse | Problem
    """

    return (
        await asyncio_detailed(
            id=id,
            client=client,
            body=body,
        )
    ).parsed
