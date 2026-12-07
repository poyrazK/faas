from http import HTTPStatus
from typing import Any
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.release_rebuild_lookup import ReleaseRebuildLookup
from ...types import UNSET, Response, Unset


def _get_kwargs(
    *,
    url_query: str,
    rebuild_id: UUID | Unset = UNSET,
    app_id: list[UUID] | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["url"] = url_query

    json_rebuild_id: str | Unset = UNSET
    if not isinstance(rebuild_id, Unset):
        json_rebuild_id = str(rebuild_id)
    params["rebuild_id"] = json_rebuild_id

    json_app_id: list[str] | Unset = UNSET
    if not isinstance(app_id, Unset):
        json_app_id = []
        for app_id_item_data in app_id:
            app_id_item = str(app_id_item_data)
            json_app_id.append(app_id_item)

    params["app_id"] = json_app_id

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/releases/rebuild-lookup",
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ReleaseRebuildLookup | None:
    if response.status_code == 200:
        response_200 = ReleaseRebuildLookup.from_dict(response.json())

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

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | ReleaseRebuildLookup]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    *,
    client: AuthenticatedClient | Client,
    url_query: str,
    rebuild_id: UUID | Unset = UNSET,
    app_id: list[UUID] | Unset = UNSET,
) -> Response[Problem | ReleaseRebuildLookup]:
    """Open an exact PR preview or find saved rebuilds from a link.

     An exact preview deployment link returns the authorized preview and its stored evidence. A GitHub
    pull request or rebuild link returns app-authorized rebuild choices. Supply an offered rebuild ID to
    select one against the same link.

    Args:
        url_query (str):
        rebuild_id (UUID | Unset):
        app_id (list[UUID] | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseRebuildLookup]
    """

    kwargs = _get_kwargs(
        url_query=url_query,
        rebuild_id=rebuild_id,
        app_id=app_id,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    *,
    client: AuthenticatedClient | Client,
    url_query: str,
    rebuild_id: UUID | Unset = UNSET,
    app_id: list[UUID] | Unset = UNSET,
) -> Problem | ReleaseRebuildLookup | None:
    """Open an exact PR preview or find saved rebuilds from a link.

     An exact preview deployment link returns the authorized preview and its stored evidence. A GitHub
    pull request or rebuild link returns app-authorized rebuild choices. Supply an offered rebuild ID to
    select one against the same link.

    Args:
        url_query (str):
        rebuild_id (UUID | Unset):
        app_id (list[UUID] | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseRebuildLookup
    """

    return sync_detailed(
        client=client,
        url_query=url_query,
        rebuild_id=rebuild_id,
        app_id=app_id,
    ).parsed


async def asyncio_detailed(
    *,
    client: AuthenticatedClient | Client,
    url_query: str,
    rebuild_id: UUID | Unset = UNSET,
    app_id: list[UUID] | Unset = UNSET,
) -> Response[Problem | ReleaseRebuildLookup]:
    """Open an exact PR preview or find saved rebuilds from a link.

     An exact preview deployment link returns the authorized preview and its stored evidence. A GitHub
    pull request or rebuild link returns app-authorized rebuild choices. Supply an offered rebuild ID to
    select one against the same link.

    Args:
        url_query (str):
        rebuild_id (UUID | Unset):
        app_id (list[UUID] | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseRebuildLookup]
    """

    kwargs = _get_kwargs(
        url_query=url_query,
        rebuild_id=rebuild_id,
        app_id=app_id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    *,
    client: AuthenticatedClient | Client,
    url_query: str,
    rebuild_id: UUID | Unset = UNSET,
    app_id: list[UUID] | Unset = UNSET,
) -> Problem | ReleaseRebuildLookup | None:
    """Open an exact PR preview or find saved rebuilds from a link.

     An exact preview deployment link returns the authorized preview and its stored evidence. A GitHub
    pull request or rebuild link returns app-authorized rebuild choices. Supply an offered rebuild ID to
    select one against the same link.

    Args:
        url_query (str):
        rebuild_id (UUID | Unset):
        app_id (list[UUID] | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseRebuildLookup
    """

    return (
        await asyncio_detailed(
            client=client,
            url_query=url_query,
            rebuild_id=rebuild_id,
            app_id=app_id,
        )
    ).parsed
