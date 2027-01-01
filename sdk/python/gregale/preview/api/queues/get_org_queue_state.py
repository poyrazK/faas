from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.queue_state_response import QueueStateResponse
from ...types import Response


def _get_kwargs(
    organization: str,
    slug: str,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/apps/{slug}/queues/state".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | QueueStateResponse | None:
    if response.status_code == 200:
        response_200 = QueueStateResponse.from_dict(response.json())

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

    if response.status_code == 500:
        response_500 = Problem.from_dict(response.json())

        return response_500

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | QueueStateResponse]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    organization: str,
    slug: str,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | QueueStateResponse]:
    """Organization queues: Read queue depth, in-flight count, and oldest pending age

     Organization queues: Read queue depth, in-flight count, and oldest pending age. Owners, admins,
    developers and viewers can read metadata. Requires current membership and the corresponding
    credential scope. Mutations require organization billing adoption. IDs, messages, retries and
    receipts survive creator erasure. Read-only depth / in-flight / oldest-pending stats. NO lease is
    acquired and no row is mutated — the response can be polled at
    any cadence without affecting drain behaviour. Free plans can
    call this for diagnostics even though they cannot send.

    Args:
        organization (str):
        slug (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | QueueStateResponse]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    slug: str,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | QueueStateResponse | None:
    """Organization queues: Read queue depth, in-flight count, and oldest pending age

     Organization queues: Read queue depth, in-flight count, and oldest pending age. Owners, admins,
    developers and viewers can read metadata. Requires current membership and the corresponding
    credential scope. Mutations require organization billing adoption. IDs, messages, retries and
    receipts survive creator erasure. Read-only depth / in-flight / oldest-pending stats. NO lease is
    acquired and no row is mutated — the response can be polled at
    any cadence without affecting drain behaviour. Free plans can
    call this for diagnostics even though they cannot send.

    Args:
        organization (str):
        slug (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | QueueStateResponse
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        client=client,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | QueueStateResponse]:
    """Organization queues: Read queue depth, in-flight count, and oldest pending age

     Organization queues: Read queue depth, in-flight count, and oldest pending age. Owners, admins,
    developers and viewers can read metadata. Requires current membership and the corresponding
    credential scope. Mutations require organization billing adoption. IDs, messages, retries and
    receipts survive creator erasure. Read-only depth / in-flight / oldest-pending stats. NO lease is
    acquired and no row is mutated — the response can be polled at
    any cadence without affecting drain behaviour. Free plans can
    call this for diagnostics even though they cannot send.

    Args:
        organization (str):
        slug (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | QueueStateResponse]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | QueueStateResponse | None:
    """Organization queues: Read queue depth, in-flight count, and oldest pending age

     Organization queues: Read queue depth, in-flight count, and oldest pending age. Owners, admins,
    developers and viewers can read metadata. Requires current membership and the corresponding
    credential scope. Mutations require organization billing adoption. IDs, messages, retries and
    receipts survive creator erasure. Read-only depth / in-flight / oldest-pending stats. NO lease is
    acquired and no row is mutated — the response can be polled at
    any cadence without affecting drain behaviour. Free plans can
    call this for diagnostics even though they cannot send.

    Args:
        organization (str):
        slug (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | QueueStateResponse
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            client=client,
        )
    ).parsed
