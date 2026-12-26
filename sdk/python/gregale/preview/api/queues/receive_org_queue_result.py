from http import HTTPStatus
from typing import Any, cast
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.queue_receive_response import QueueReceiveResponse
from ...types import Response


def _get_kwargs(
    organization: str,
    slug: str,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/orgs/{organization}/apps/{slug}/queues/receive".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Any | Problem | QueueReceiveResponse | None:
    if response.status_code == 200:
        response_200 = QueueReceiveResponse.from_dict(response.json())

        return response_200

    if response.status_code == 204:
        response_204 = cast(Any, None)
        return response_204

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
) -> Response[Any | Problem | QueueReceiveResponse]:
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
) -> Response[Any | Problem | QueueReceiveResponse]:
    """Organization queues: Long-poll for the next dispatched row

     Organization queues: Long-poll for the next dispatched row. Owners, admins and developers can
    configure and operate queues. Requires current membership and the corresponding credential scope.
    Mutations require organization billing adoption. IDs, messages, retries and receipts survive creator
    erasure. Returns 200 with the dequeued row, or 204 (no body) if the
    server-side 30s budget elapses with no event. The customer
    retries on 204.

    Args:
        organization (str):
        slug (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Any | Problem | QueueReceiveResponse]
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
) -> Any | Problem | QueueReceiveResponse | None:
    """Organization queues: Long-poll for the next dispatched row

     Organization queues: Long-poll for the next dispatched row. Owners, admins and developers can
    configure and operate queues. Requires current membership and the corresponding credential scope.
    Mutations require organization billing adoption. IDs, messages, retries and receipts survive creator
    erasure. Returns 200 with the dequeued row, or 204 (no body) if the
    server-side 30s budget elapses with no event. The customer
    retries on 204.

    Args:
        organization (str):
        slug (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Any | Problem | QueueReceiveResponse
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
) -> Response[Any | Problem | QueueReceiveResponse]:
    """Organization queues: Long-poll for the next dispatched row

     Organization queues: Long-poll for the next dispatched row. Owners, admins and developers can
    configure and operate queues. Requires current membership and the corresponding credential scope.
    Mutations require organization billing adoption. IDs, messages, retries and receipts survive creator
    erasure. Returns 200 with the dequeued row, or 204 (no body) if the
    server-side 30s budget elapses with no event. The customer
    retries on 204.

    Args:
        organization (str):
        slug (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Any | Problem | QueueReceiveResponse]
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
) -> Any | Problem | QueueReceiveResponse | None:
    """Organization queues: Long-poll for the next dispatched row

     Organization queues: Long-poll for the next dispatched row. Owners, admins and developers can
    configure and operate queues. Requires current membership and the corresponding credential scope.
    Mutations require organization billing adoption. IDs, messages, retries and receipts survive creator
    erasure. Returns 200 with the dequeued row, or 204 (no body) if the
    server-side 30s budget elapses with no event. The customer
    retries on 204.

    Args:
        organization (str):
        slug (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Any | Problem | QueueReceiveResponse
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            client=client,
        )
    ).parsed
