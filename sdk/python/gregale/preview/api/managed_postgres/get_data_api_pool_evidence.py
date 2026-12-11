from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ...client import AuthenticatedClient, Client
from ...models.data_api_pool_evidence import DataAPIPoolEvidence
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    binding: UUID,
    *,
    environment: str | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["environment"] = environment

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/data-api/pool-evidence/{binding}".format(
            slug=quote(str(slug), safe=""),
            binding=quote(str(binding), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> DataAPIPoolEvidence | Problem:
    if response.status_code == 200:
        response_200 = DataAPIPoolEvidence.from_dict(response.json())

        return response_200

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[DataAPIPoolEvidence | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    binding: UUID,
    *,
    client: AuthenticatedClient | Client,
    environment: str | Unset = UNSET,
) -> Response[DataAPIPoolEvidence | Problem]:
    """Read the serving release's observed Data API pool cap

     Returns cached evidence for an exact app, scope and database binding. Requires managed PostgreSQL
    read permission. Uses catalog metadata and leaves sleeping databases idle.

    Args:
        slug (str):
        binding (UUID):
        environment (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DataAPIPoolEvidence | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        binding=binding,
        environment=environment,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    binding: UUID,
    *,
    client: AuthenticatedClient | Client,
    environment: str | Unset = UNSET,
) -> DataAPIPoolEvidence | Problem | None:
    """Read the serving release's observed Data API pool cap

     Returns cached evidence for an exact app, scope and database binding. Requires managed PostgreSQL
    read permission. Uses catalog metadata and leaves sleeping databases idle.

    Args:
        slug (str):
        binding (UUID):
        environment (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DataAPIPoolEvidence | Problem
    """

    return sync_detailed(
        slug=slug,
        binding=binding,
        client=client,
        environment=environment,
    ).parsed


async def asyncio_detailed(
    slug: str,
    binding: UUID,
    *,
    client: AuthenticatedClient | Client,
    environment: str | Unset = UNSET,
) -> Response[DataAPIPoolEvidence | Problem]:
    """Read the serving release's observed Data API pool cap

     Returns cached evidence for an exact app, scope and database binding. Requires managed PostgreSQL
    read permission. Uses catalog metadata and leaves sleeping databases idle.

    Args:
        slug (str):
        binding (UUID):
        environment (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DataAPIPoolEvidence | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        binding=binding,
        environment=environment,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    binding: UUID,
    *,
    client: AuthenticatedClient | Client,
    environment: str | Unset = UNSET,
) -> DataAPIPoolEvidence | Problem | None:
    """Read the serving release's observed Data API pool cap

     Returns cached evidence for an exact app, scope and database binding. Requires managed PostgreSQL
    read permission. Uses catalog metadata and leaves sleeping databases idle.

    Args:
        slug (str):
        binding (UUID):
        environment (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DataAPIPoolEvidence | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            binding=binding,
            client=client,
            environment=environment,
        )
    ).parsed
