from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.create_hosted_agent_run_request import CreateHostedAgentRunRequest
from ...models.hosted_agent_run import HostedAgentRun
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    agent: str,
    *,
    body: CreateHostedAgentRunRequest,
    idempotency_key: str | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}
    if not isinstance(idempotency_key, Unset):
        headers["Idempotency-Key"] = idempotency_key

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/agents/{agent}/runs".format(
            agent=quote(str(agent), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> HostedAgentRun | Problem | None:
    if response.status_code == 200:
        response_200 = HostedAgentRun.from_dict(response.json())

        return response_200

    if response.status_code == 202:
        response_202 = HostedAgentRun.from_dict(response.json())

        return response_202

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 402:
        response_402 = Problem.from_dict(response.json())

        return response_402

    if response.status_code == 403:
        response_403 = Problem.from_dict(response.json())

        return response_403

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 409:
        response_409 = Problem.from_dict(response.json())

        return response_409

    if response.status_code == 422:
        response_422 = Problem.from_dict(response.json())

        return response_422

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[HostedAgentRun | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    agent: str,
    *,
    client: AuthenticatedClient | Client,
    body: CreateHostedAgentRunRequest,
    idempotency_key: str | Unset = UNSET,
) -> Response[HostedAgentRun | Problem]:
    """Start a run of a hosted agent.

     A dedupe key that matches an earlier run returns that run.

    Args:
        agent (str):
        idempotency_key (str | Unset):
        body (CreateHostedAgentRunRequest): The input of a run. Without a version, the run uses
            the latest one.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[HostedAgentRun | Problem]
    """

    kwargs = _get_kwargs(
        agent=agent,
        body=body,
        idempotency_key=idempotency_key,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    agent: str,
    *,
    client: AuthenticatedClient | Client,
    body: CreateHostedAgentRunRequest,
    idempotency_key: str | Unset = UNSET,
) -> HostedAgentRun | Problem | None:
    """Start a run of a hosted agent.

     A dedupe key that matches an earlier run returns that run.

    Args:
        agent (str):
        idempotency_key (str | Unset):
        body (CreateHostedAgentRunRequest): The input of a run. Without a version, the run uses
            the latest one.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        HostedAgentRun | Problem
    """

    return sync_detailed(
        agent=agent,
        client=client,
        body=body,
        idempotency_key=idempotency_key,
    ).parsed


async def asyncio_detailed(
    agent: str,
    *,
    client: AuthenticatedClient | Client,
    body: CreateHostedAgentRunRequest,
    idempotency_key: str | Unset = UNSET,
) -> Response[HostedAgentRun | Problem]:
    """Start a run of a hosted agent.

     A dedupe key that matches an earlier run returns that run.

    Args:
        agent (str):
        idempotency_key (str | Unset):
        body (CreateHostedAgentRunRequest): The input of a run. Without a version, the run uses
            the latest one.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[HostedAgentRun | Problem]
    """

    kwargs = _get_kwargs(
        agent=agent,
        body=body,
        idempotency_key=idempotency_key,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    agent: str,
    *,
    client: AuthenticatedClient | Client,
    body: CreateHostedAgentRunRequest,
    idempotency_key: str | Unset = UNSET,
) -> HostedAgentRun | Problem | None:
    """Start a run of a hosted agent.

     A dedupe key that matches an earlier run returns that run.

    Args:
        agent (str):
        idempotency_key (str | Unset):
        body (CreateHostedAgentRunRequest): The input of a run. Without a version, the run uses
            the latest one.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        HostedAgentRun | Problem
    """

    return (
        await asyncio_detailed(
            agent=agent,
            client=client,
            body=body,
            idempotency_key=idempotency_key,
        )
    ).parsed
