from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.dev_postgres_local_login_request import DevPostgresLocalLoginRequest
from ...models.dev_postgres_local_login_response import DevPostgresLocalLoginResponse
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    project: str,
    *,
    body: DevPostgresLocalLoginRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/dev/sessions/{project}/postgres/local-logins".format(
            project=quote(str(project), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> DevPostgresLocalLoginResponse | Problem | None:
    if response.status_code == 201:
        response_201 = DevPostgresLocalLoginResponse.from_dict(response.json())

        return response_201

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 409:
        response_409 = Problem.from_dict(response.json())

        return response_409

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[DevPostgresLocalLoginResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    project: str,
    *,
    client: AuthenticatedClient | Client,
    body: DevPostgresLocalLoginRequest,
) -> Response[DevPostgresLocalLoginResponse | Problem]:
    """Issue a local login for the developer session's database.

     Creates a read_write login and a migration login on the session's own developer database, for
    `gregale dev --local`. The connection URLs are returned once and never stored. A login expires at
    the session lease end or after 12 hours, whichever comes first; a session holds at most 4 open
    logins.

    Args:
        project (str):
        body (DevPostgresLocalLoginRequest): Selects the developer session whose database gets a
            local login.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DevPostgresLocalLoginResponse | Problem]
    """

    kwargs = _get_kwargs(
        project=project,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    project: str,
    *,
    client: AuthenticatedClient | Client,
    body: DevPostgresLocalLoginRequest,
) -> DevPostgresLocalLoginResponse | Problem | None:
    """Issue a local login for the developer session's database.

     Creates a read_write login and a migration login on the session's own developer database, for
    `gregale dev --local`. The connection URLs are returned once and never stored. A login expires at
    the session lease end or after 12 hours, whichever comes first; a session holds at most 4 open
    logins.

    Args:
        project (str):
        body (DevPostgresLocalLoginRequest): Selects the developer session whose database gets a
            local login.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DevPostgresLocalLoginResponse | Problem
    """

    return sync_detailed(
        project=project,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    project: str,
    *,
    client: AuthenticatedClient | Client,
    body: DevPostgresLocalLoginRequest,
) -> Response[DevPostgresLocalLoginResponse | Problem]:
    """Issue a local login for the developer session's database.

     Creates a read_write login and a migration login on the session's own developer database, for
    `gregale dev --local`. The connection URLs are returned once and never stored. A login expires at
    the session lease end or after 12 hours, whichever comes first; a session holds at most 4 open
    logins.

    Args:
        project (str):
        body (DevPostgresLocalLoginRequest): Selects the developer session whose database gets a
            local login.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DevPostgresLocalLoginResponse | Problem]
    """

    kwargs = _get_kwargs(
        project=project,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    project: str,
    *,
    client: AuthenticatedClient | Client,
    body: DevPostgresLocalLoginRequest,
) -> DevPostgresLocalLoginResponse | Problem | None:
    """Issue a local login for the developer session's database.

     Creates a read_write login and a migration login on the session's own developer database, for
    `gregale dev --local`. The connection URLs are returned once and never stored. A login expires at
    the session lease end or after 12 hours, whichever comes first; a session holds at most 4 open
    logins.

    Args:
        project (str):
        body (DevPostgresLocalLoginRequest): Selects the developer session whose database gets a
            local login.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DevPostgresLocalLoginResponse | Problem
    """

    return (
        await asyncio_detailed(
            project=project,
            client=client,
            body=body,
        )
    ).parsed
