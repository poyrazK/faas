from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.postgres_migration_pull_request import PostgresMigrationPullRequest
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    number: int,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/postgres/rehearsals/pull-requests/{number}".format(
            slug=quote(str(slug), safe=""),
            number=quote(str(number), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> PostgresMigrationPullRequest | Problem | None:
    if response.status_code == 200:
        response_200 = PostgresMigrationPullRequest.from_dict(response.json())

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

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[PostgresMigrationPullRequest | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    number: int,
    *,
    client: AuthenticatedClient,
) -> Response[PostgresMigrationPullRequest | Problem]:
    """Read the current pull request's PostgreSQL rehearsal

     Requires pilot enrollment, PostgreSQL read permission and access to
    the app. Verifies the current base branch and candidate on GitHub.
    Returns stale evidence status after either commit changes, even if
    the candidate commit is unchanged. Returns unverified when GitHub
    cannot confirm the pair.

    Args:
        slug (str):
        number (int):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PostgresMigrationPullRequest | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        number=number,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    number: int,
    *,
    client: AuthenticatedClient,
) -> PostgresMigrationPullRequest | Problem | None:
    """Read the current pull request's PostgreSQL rehearsal

     Requires pilot enrollment, PostgreSQL read permission and access to
    the app. Verifies the current base branch and candidate on GitHub.
    Returns stale evidence status after either commit changes, even if
    the candidate commit is unchanged. Returns unverified when GitHub
    cannot confirm the pair.

    Args:
        slug (str):
        number (int):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PostgresMigrationPullRequest | Problem
    """

    return sync_detailed(
        slug=slug,
        number=number,
        client=client,
    ).parsed


async def asyncio_detailed(
    slug: str,
    number: int,
    *,
    client: AuthenticatedClient,
) -> Response[PostgresMigrationPullRequest | Problem]:
    """Read the current pull request's PostgreSQL rehearsal

     Requires pilot enrollment, PostgreSQL read permission and access to
    the app. Verifies the current base branch and candidate on GitHub.
    Returns stale evidence status after either commit changes, even if
    the candidate commit is unchanged. Returns unverified when GitHub
    cannot confirm the pair.

    Args:
        slug (str):
        number (int):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[PostgresMigrationPullRequest | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        number=number,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    number: int,
    *,
    client: AuthenticatedClient,
) -> PostgresMigrationPullRequest | Problem | None:
    """Read the current pull request's PostgreSQL rehearsal

     Requires pilot enrollment, PostgreSQL read permission and access to
    the app. Verifies the current base branch and candidate on GitHub.
    Returns stale evidence status after either commit changes, even if
    the candidate commit is unchanged. Returns unverified when GitHub
    cannot confirm the pair.

    Args:
        slug (str):
        number (int):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        PostgresMigrationPullRequest | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            number=number,
            client=client,
        )
    ).parsed
