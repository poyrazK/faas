from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ...client import AuthenticatedClient, Client
from ...models.app_rollback_targets import AppRollbackTargets
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    *,
    before_revision: int | Unset = UNSET,
    cursor: str | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["before_revision"] = before_revision

    params["cursor"] = cursor

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/rollbacks/targets".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> AppRollbackTargets | Problem:
    if response.status_code == 200:
        response_200 = AppRollbackTargets.from_dict(response.json())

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

    if response.status_code == 409:
        response_409 = Problem.from_dict(response.json())

        return response_409

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    response_default = Problem.from_dict(response.json())

    return response_default


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[AppRollbackTargets | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    before_revision: int | Unset = UNSET,
    cursor: str | Unset = UNSET,
) -> Response[AppRollbackTargets | Problem]:
    """List recent and protected production rollback targets.

     Reports known blockers for up to 10 code rollback targets. Health is historical and a manual hold
    does not provide health evidence. The first page includes the most recently verified target when
    available, even if it is blocked.

    Args:
        slug (str):
        before_revision (int | Unset):
        cursor (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AppRollbackTargets | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        before_revision=before_revision,
        cursor=cursor,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    before_revision: int | Unset = UNSET,
    cursor: str | Unset = UNSET,
) -> AppRollbackTargets | Problem | None:
    """List recent and protected production rollback targets.

     Reports known blockers for up to 10 code rollback targets. Health is historical and a manual hold
    does not provide health evidence. The first page includes the most recently verified target when
    available, even if it is blocked.

    Args:
        slug (str):
        before_revision (int | Unset):
        cursor (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AppRollbackTargets | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        before_revision=before_revision,
        cursor=cursor,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    before_revision: int | Unset = UNSET,
    cursor: str | Unset = UNSET,
) -> Response[AppRollbackTargets | Problem]:
    """List recent and protected production rollback targets.

     Reports known blockers for up to 10 code rollback targets. Health is historical and a manual hold
    does not provide health evidence. The first page includes the most recently verified target when
    available, even if it is blocked.

    Args:
        slug (str):
        before_revision (int | Unset):
        cursor (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AppRollbackTargets | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        before_revision=before_revision,
        cursor=cursor,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    before_revision: int | Unset = UNSET,
    cursor: str | Unset = UNSET,
) -> AppRollbackTargets | Problem | None:
    """List recent and protected production rollback targets.

     Reports known blockers for up to 10 code rollback targets. Health is historical and a manual hold
    does not provide health evidence. The first page includes the most recently verified target when
    available, even if it is blocked.

    Args:
        slug (str):
        before_revision (int | Unset):
        cursor (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AppRollbackTargets | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            before_revision=before_revision,
            cursor=cursor,
        )
    ).parsed
