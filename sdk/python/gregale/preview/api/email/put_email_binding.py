from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.email_binding import EmailBinding
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    app: str,
    environment: str,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/email/bindings/{app}/{environment}".format(
            app=quote(str(app), safe=""),
            environment=quote(str(environment), safe=""),
        ),
    }

    return _kwargs


def _parse_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> EmailBinding | Problem | None:
    if response.status_code == 200:
        response_200 = EmailBinding.from_dict(response.json())

        return response_200

    if response.status_code == 201:
        response_201 = EmailBinding.from_dict(response.json())

        return response_201

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 402:
        response_402 = Problem.from_dict(response.json())

        return response_402

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[EmailBinding | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    app: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
) -> Response[EmailBinding | Problem]:
    """Bind email to an app in one environment.

     Lets the app's deployments in the environment send email with a gregale:email workload token instead
    of an API key. Idempotent.

    Args:
        app (str):
        environment (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[EmailBinding | Problem]
    """

    kwargs = _get_kwargs(
        app=app,
        environment=environment,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    app: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
) -> EmailBinding | Problem | None:
    """Bind email to an app in one environment.

     Lets the app's deployments in the environment send email with a gregale:email workload token instead
    of an API key. Idempotent.

    Args:
        app (str):
        environment (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        EmailBinding | Problem
    """

    return sync_detailed(
        app=app,
        environment=environment,
        client=client,
    ).parsed


async def asyncio_detailed(
    app: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
) -> Response[EmailBinding | Problem]:
    """Bind email to an app in one environment.

     Lets the app's deployments in the environment send email with a gregale:email workload token instead
    of an API key. Idempotent.

    Args:
        app (str):
        environment (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[EmailBinding | Problem]
    """

    kwargs = _get_kwargs(
        app=app,
        environment=environment,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    app: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
) -> EmailBinding | Problem | None:
    """Bind email to an app in one environment.

     Lets the app's deployments in the environment send email with a gregale:email workload token instead
    of an API key. Idempotent.

    Args:
        app (str):
        environment (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        EmailBinding | Problem
    """

    return (
        await asyncio_detailed(
            app=app,
            environment=environment,
            client=client,
        )
    ).parsed
