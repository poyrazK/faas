from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.workflow_agent_session import WorkflowAgentSession
from ...models.workflow_agent_session_options import WorkflowAgentSessionOptions
from ...types import Response


def _get_kwargs(
    slug: str,
    name: str,
    *,
    body: WorkflowAgentSessionOptions,
    idempotency_key: str,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}
    headers["Idempotency-Key"] = idempotency_key

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/workflows/{name}/agent-sessions".format(
            slug=quote(str(slug), safe=""),
            name=quote(str(name), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | WorkflowAgentSession | None:
    if response.status_code == 201:
        response_201 = WorkflowAgentSession.from_dict(response.json())

        return response_201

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

    if response.status_code == 409:
        response_409 = Problem.from_dict(response.json())

        return response_409

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | WorkflowAgentSession]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
    body: WorkflowAgentSessionOptions,
    idempotency_key: str,
) -> Response[Problem | WorkflowAgentSession]:
    """Create a persistent session for a code workflow.

     Requires agent access and a production app without platform tenants. Requires deploy write scope.

    Args:
        slug (str):
        name (str):
        idempotency_key (str):
        body (WorkflowAgentSessionOptions): Lifetime and budget for a new agent session.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | WorkflowAgentSession]
    """

    kwargs = _get_kwargs(
        slug=slug,
        name=name,
        body=body,
        idempotency_key=idempotency_key,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
    body: WorkflowAgentSessionOptions,
    idempotency_key: str,
) -> Problem | WorkflowAgentSession | None:
    """Create a persistent session for a code workflow.

     Requires agent access and a production app without platform tenants. Requires deploy write scope.

    Args:
        slug (str):
        name (str):
        idempotency_key (str):
        body (WorkflowAgentSessionOptions): Lifetime and budget for a new agent session.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | WorkflowAgentSession
    """

    return sync_detailed(
        slug=slug,
        name=name,
        client=client,
        body=body,
        idempotency_key=idempotency_key,
    ).parsed


async def asyncio_detailed(
    slug: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
    body: WorkflowAgentSessionOptions,
    idempotency_key: str,
) -> Response[Problem | WorkflowAgentSession]:
    """Create a persistent session for a code workflow.

     Requires agent access and a production app without platform tenants. Requires deploy write scope.

    Args:
        slug (str):
        name (str):
        idempotency_key (str):
        body (WorkflowAgentSessionOptions): Lifetime and budget for a new agent session.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | WorkflowAgentSession]
    """

    kwargs = _get_kwargs(
        slug=slug,
        name=name,
        body=body,
        idempotency_key=idempotency_key,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    name: str,
    *,
    client: AuthenticatedClient | Client,
    body: WorkflowAgentSessionOptions,
    idempotency_key: str,
) -> Problem | WorkflowAgentSession | None:
    """Create a persistent session for a code workflow.

     Requires agent access and a production app without platform tenants. Requires deploy write scope.

    Args:
        slug (str):
        name (str):
        idempotency_key (str):
        body (WorkflowAgentSessionOptions): Lifetime and budget for a new agent session.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | WorkflowAgentSession
    """

    return (
        await asyncio_detailed(
            slug=slug,
            name=name,
            client=client,
            body=body,
            idempotency_key=idempotency_key,
        )
    ).parsed
