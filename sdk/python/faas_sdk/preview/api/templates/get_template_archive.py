from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    name: str,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/templates/{name}/archive".format(
            name=quote(str(name), safe=""),
        ),
    }

    return _kwargs


def _parse_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> Problem | None:
    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> Response[Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    name: str,
    *,
    client: AuthenticatedClient,
) -> Response[Problem]:
    """Archive of a one-click starter, for the console to deploy.

     Cookie-session-authenticated (NOT API-key), like the catalog
    (ADR-20261206162856). Returns the tar.gz that `gregale deploy
    --template NAME` uploads. The console uploads it through
    `POST /v1/uploads` when a starter's catalog row carries `deploy`.

    Only a listed starter with a `deploy` hint is served, and only while
    the `one_click_starters` platform flag is on for the account. Any
    other name answers 404 `not_found`.

    Args:
        name (str):  Example: hello-node.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem]
    """

    kwargs = _get_kwargs(
        name=name,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    name: str,
    *,
    client: AuthenticatedClient,
) -> Problem | None:
    """Archive of a one-click starter, for the console to deploy.

     Cookie-session-authenticated (NOT API-key), like the catalog
    (ADR-20261206162856). Returns the tar.gz that `gregale deploy
    --template NAME` uploads. The console uploads it through
    `POST /v1/uploads` when a starter's catalog row carries `deploy`.

    Only a listed starter with a `deploy` hint is served, and only while
    the `one_click_starters` platform flag is on for the account. Any
    other name answers 404 `not_found`.

    Args:
        name (str):  Example: hello-node.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem
    """

    return sync_detailed(
        name=name,
        client=client,
    ).parsed


async def asyncio_detailed(
    name: str,
    *,
    client: AuthenticatedClient,
) -> Response[Problem]:
    """Archive of a one-click starter, for the console to deploy.

     Cookie-session-authenticated (NOT API-key), like the catalog
    (ADR-20261206162856). Returns the tar.gz that `gregale deploy
    --template NAME` uploads. The console uploads it through
    `POST /v1/uploads` when a starter's catalog row carries `deploy`.

    Only a listed starter with a `deploy` hint is served, and only while
    the `one_click_starters` platform flag is on for the account. Any
    other name answers 404 `not_found`.

    Args:
        name (str):  Example: hello-node.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem]
    """

    kwargs = _get_kwargs(
        name=name,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    name: str,
    *,
    client: AuthenticatedClient,
) -> Problem | None:
    """Archive of a one-click starter, for the console to deploy.

     Cookie-session-authenticated (NOT API-key), like the catalog
    (ADR-20261206162856). Returns the tar.gz that `gregale deploy
    --template NAME` uploads. The console uploads it through
    `POST /v1/uploads` when a starter's catalog row carries `deploy`.

    Only a listed starter with a `deploy` hint is served, and only while
    the `one_click_starters` platform flag is on for the account. Any
    other name answers 404 `not_found`.

    Args:
        name (str):  Example: hello-node.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem
    """

    return (
        await asyncio_detailed(
            name=name,
            client=client,
        )
    ).parsed
