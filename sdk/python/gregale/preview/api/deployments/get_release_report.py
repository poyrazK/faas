from http import HTTPStatus
from typing import Any

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.release_report import ReleaseReport
from ...types import UNSET, Response, Unset


def _get_kwargs(
    *,
    app: str | Unset = UNSET,
    days: int | Unset = 30,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["app"] = app

    params["days"] = days

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/release-report",
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ReleaseReport | None:
    if response.status_code == 200:
        response_200 = ReleaseReport.from_dict(response.json())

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

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | ReleaseReport]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    *,
    client: AuthenticatedClient | Client,
    app: str | Unset = UNSET,
    days: int | Unset = 30,
) -> Response[Problem | ReleaseReport]:
    """Count production releases, failed releases and the time to recover.

     Counts releases by when they first took production traffic, and compares the period with the same
    number of days before it. A failed release was rolled back, or aborted after it took traffic.

    Args:
        app (str | Unset):
        days (int | Unset):  Default: 30.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseReport]
    """

    kwargs = _get_kwargs(
        app=app,
        days=days,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    *,
    client: AuthenticatedClient | Client,
    app: str | Unset = UNSET,
    days: int | Unset = 30,
) -> Problem | ReleaseReport | None:
    """Count production releases, failed releases and the time to recover.

     Counts releases by when they first took production traffic, and compares the period with the same
    number of days before it. A failed release was rolled back, or aborted after it took traffic.

    Args:
        app (str | Unset):
        days (int | Unset):  Default: 30.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseReport
    """

    return sync_detailed(
        client=client,
        app=app,
        days=days,
    ).parsed


async def asyncio_detailed(
    *,
    client: AuthenticatedClient | Client,
    app: str | Unset = UNSET,
    days: int | Unset = 30,
) -> Response[Problem | ReleaseReport]:
    """Count production releases, failed releases and the time to recover.

     Counts releases by when they first took production traffic, and compares the period with the same
    number of days before it. A failed release was rolled back, or aborted after it took traffic.

    Args:
        app (str | Unset):
        days (int | Unset):  Default: 30.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ReleaseReport]
    """

    kwargs = _get_kwargs(
        app=app,
        days=days,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    *,
    client: AuthenticatedClient | Client,
    app: str | Unset = UNSET,
    days: int | Unset = 30,
) -> Problem | ReleaseReport | None:
    """Count production releases, failed releases and the time to recover.

     Counts releases by when they first took production traffic, and compares the period with the same
    number of days before it. A failed release was rolled back, or aborted after it took traffic.

    Args:
        app (str | Unset):
        days (int | Unset):  Default: 30.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ReleaseReport
    """

    return (
        await asyncio_detailed(
            client=client,
            app=app,
            days=days,
        )
    ).parsed
