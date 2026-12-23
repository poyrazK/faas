from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.ai_agent_trial_job import AIAgentTrialJob
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    trial: UUID,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/ai-rollouts/trials/{trial}".format(
            slug=quote(str(slug), safe=""),
            trial=quote(str(trial), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> AIAgentTrialJob | Problem | None:
    if response.status_code == 200:
        response_200 = AIAgentTrialJob.from_dict(response.json())

        return response_200

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 403:
        response_403 = Problem.from_dict(response.json())

        return response_403

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[AIAgentTrialJob | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    trial: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[AIAgentTrialJob | Problem]:
    """Inspect a simulated support agent trial.

     Private pilot. Requires MFA, read and AI content read. Reports expire after one day.

    Args:
        slug (str):
        trial (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AIAgentTrialJob | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        trial=trial,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    trial: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> AIAgentTrialJob | Problem | None:
    """Inspect a simulated support agent trial.

     Private pilot. Requires MFA, read and AI content read. Reports expire after one day.

    Args:
        slug (str):
        trial (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AIAgentTrialJob | Problem
    """

    return sync_detailed(
        slug=slug,
        trial=trial,
        client=client,
    ).parsed


async def asyncio_detailed(
    slug: str,
    trial: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[AIAgentTrialJob | Problem]:
    """Inspect a simulated support agent trial.

     Private pilot. Requires MFA, read and AI content read. Reports expire after one day.

    Args:
        slug (str):
        trial (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AIAgentTrialJob | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        trial=trial,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    trial: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> AIAgentTrialJob | Problem | None:
    """Inspect a simulated support agent trial.

     Private pilot. Requires MFA, read and AI content read. Reports expire after one day.

    Args:
        slug (str):
        trial (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AIAgentTrialJob | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            trial=trial,
            client=client,
        )
    ).parsed
