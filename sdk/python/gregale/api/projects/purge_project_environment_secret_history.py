from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.secret_history_purge_response import SecretHistoryPurgeResponse
from ...types import Response


def _get_kwargs(
    slug: str,
    environment: str,
    key: str,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "delete",
        "url": "/v1/projects/{slug}/environments/{environment}/secrets/{key}/versions".format(
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
            key=quote(str(key), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | SecretHistoryPurgeResponse | None:
    if response.status_code == 200:
        response_200 = SecretHistoryPurgeResponse.from_dict(response.json())

        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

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
) -> Response[Problem | SecretHistoryPurgeResponse]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    environment: str,
    key: str,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | SecretHistoryPurgeResponse]:
    """Destroy a shared project secret's retained earlier values.

     Deletes every retained earlier value of a secret shared by a project
    environment and keeps its current value, so a leaked value can be
    destroyed after a rotation without removing the key the
    environment's services still read. A key already removed still has
    its retained values purged. Services are not restarted and no
    configuration changes. A key with no earlier values purges nothing.

    Args:
        slug (str):
        environment (str):
        key (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SecretHistoryPurgeResponse]
    """

    kwargs = _get_kwargs(
        slug=slug,
        environment=environment,
        key=key,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    environment: str,
    key: str,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | SecretHistoryPurgeResponse | None:
    """Destroy a shared project secret's retained earlier values.

     Deletes every retained earlier value of a secret shared by a project
    environment and keeps its current value, so a leaked value can be
    destroyed after a rotation without removing the key the
    environment's services still read. A key already removed still has
    its retained values purged. Services are not restarted and no
    configuration changes. A key with no earlier values purges nothing.

    Args:
        slug (str):
        environment (str):
        key (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SecretHistoryPurgeResponse
    """

    return sync_detailed(
        slug=slug,
        environment=environment,
        key=key,
        client=client,
    ).parsed


async def asyncio_detailed(
    slug: str,
    environment: str,
    key: str,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | SecretHistoryPurgeResponse]:
    """Destroy a shared project secret's retained earlier values.

     Deletes every retained earlier value of a secret shared by a project
    environment and keeps its current value, so a leaked value can be
    destroyed after a rotation without removing the key the
    environment's services still read. A key already removed still has
    its retained values purged. Services are not restarted and no
    configuration changes. A key with no earlier values purges nothing.

    Args:
        slug (str):
        environment (str):
        key (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | SecretHistoryPurgeResponse]
    """

    kwargs = _get_kwargs(
        slug=slug,
        environment=environment,
        key=key,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    environment: str,
    key: str,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | SecretHistoryPurgeResponse | None:
    """Destroy a shared project secret's retained earlier values.

     Deletes every retained earlier value of a secret shared by a project
    environment and keeps its current value, so a leaked value can be
    destroyed after a rotation without removing the key the
    environment's services still read. A key already removed still has
    its retained values purged. Services are not restarted and no
    configuration changes. A key with no earlier values purges nothing.

    Args:
        slug (str):
        environment (str):
        key (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | SecretHistoryPurgeResponse
    """

    return (
        await asyncio_detailed(
            slug=slug,
            environment=environment,
            key=key,
            client=client,
        )
    ).parsed
