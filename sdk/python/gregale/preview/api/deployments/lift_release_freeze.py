from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.release_freeze import ReleaseFreeze
from ...types import Response


def _get_kwargs(
    id: UUID,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "delete",
        "url": "/v1/freezes/{id}".format(
            id=quote(str(id), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ReleaseFreeze | None:
    if response.status_code == 200:
        response_200 = ReleaseFreeze.from_dict(response.json())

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

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | ReleaseFreeze]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | ReleaseFreeze]:
    """Lift a deploy freeze.

     Stops the freeze from withholding releases. Needs the admin scope (a signed-in session or an admin
    key); a deploy:write key gets 403. The freeze is kept, with who lifted it and when, for the audit
    trail. 404 `release_freeze_not_found` when no unlifted freeze has this ID.

    Args:
        id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseFreeze]
    """

    kwargs = _get_kwargs(
        id=id,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | ReleaseFreeze | None:
    """Lift a deploy freeze.

     Stops the freeze from withholding releases. Needs the admin scope (a signed-in session or an admin
    key); a deploy:write key gets 403. The freeze is kept, with who lifted it and when, for the audit
    trail. 404 `release_freeze_not_found` when no unlifted freeze has this ID.

    Args:
        id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseFreeze
    """

    return sync_detailed(
        id=id,
        client=client,
    ).parsed


async def asyncio_detailed(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Response[Problem | ReleaseFreeze]:
    """Lift a deploy freeze.

     Stops the freeze from withholding releases. Needs the admin scope (a signed-in session or an admin
    key); a deploy:write key gets 403. The freeze is kept, with who lifted it and when, for the audit
    trail. 404 `release_freeze_not_found` when no unlifted freeze has this ID.

    Args:
        id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseFreeze]
    """

    kwargs = _get_kwargs(
        id=id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    id: UUID,
    *,
    client: AuthenticatedClient | Client,
) -> Problem | ReleaseFreeze | None:
    """Lift a deploy freeze.

     Stops the freeze from withholding releases. Needs the admin scope (a signed-in session or an admin
    key); a deploy:write key gets 403. The freeze is kept, with who lifted it and when, for the audit
    trail. 404 `release_freeze_not_found` when no unlifted freeze has this ID.

    Args:
        id (UUID):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseFreeze
    """

    return (
        await asyncio_detailed(
            id=id,
            client=client,
        )
    ).parsed
