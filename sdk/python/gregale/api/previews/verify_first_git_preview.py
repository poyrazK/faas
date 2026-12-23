from http import HTTPStatus
from typing import Any

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.first_git_preview import FirstGitPreview
from ...models.first_git_preview_operation import FirstGitPreviewOperation
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    *,
    body: FirstGitPreviewOperation,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/first-git-previews/verify",
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> FirstGitPreview | Problem | None:
    if response.status_code == 200:
        response_200 = FirstGitPreview.from_dict(response.json())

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
) -> Response[FirstGitPreview | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    *,
    client: AuthenticatedClient | Client,
    body: FirstGitPreviewOperation,
) -> Response[FirstGitPreview | Problem]:
    """Verify the response of the exact first Git deployment.

     Requires account-wide deploy access and the operation ID. Runs the reviewed GET against the accepted
    deployment once it is ready. With stage_production, the result contains the saved production
    response metadata. With activate_production, returns the activation review or checks the public
    response against the exact activated deployment. The application request may wake the app.

    Args:
        body (FirstGitPreviewOperation): An exact Git preview operation that a developer or
            assistant can resume.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[FirstGitPreview | Problem]
    """

    kwargs = _get_kwargs(
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    *,
    client: AuthenticatedClient | Client,
    body: FirstGitPreviewOperation,
) -> FirstGitPreview | Problem | None:
    """Verify the response of the exact first Git deployment.

     Requires account-wide deploy access and the operation ID. Runs the reviewed GET against the accepted
    deployment once it is ready. With stage_production, the result contains the saved production
    response metadata. With activate_production, returns the activation review or checks the public
    response against the exact activated deployment. The application request may wake the app.

    Args:
        body (FirstGitPreviewOperation): An exact Git preview operation that a developer or
            assistant can resume.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        FirstGitPreview | Problem
    """

    return sync_detailed(
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    *,
    client: AuthenticatedClient | Client,
    body: FirstGitPreviewOperation,
) -> Response[FirstGitPreview | Problem]:
    """Verify the response of the exact first Git deployment.

     Requires account-wide deploy access and the operation ID. Runs the reviewed GET against the accepted
    deployment once it is ready. With stage_production, the result contains the saved production
    response metadata. With activate_production, returns the activation review or checks the public
    response against the exact activated deployment. The application request may wake the app.

    Args:
        body (FirstGitPreviewOperation): An exact Git preview operation that a developer or
            assistant can resume.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[FirstGitPreview | Problem]
    """

    kwargs = _get_kwargs(
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    *,
    client: AuthenticatedClient | Client,
    body: FirstGitPreviewOperation,
) -> FirstGitPreview | Problem | None:
    """Verify the response of the exact first Git deployment.

     Requires account-wide deploy access and the operation ID. Runs the reviewed GET against the accepted
    deployment once it is ready. With stage_production, the result contains the saved production
    response metadata. With activate_production, returns the activation review or checks the public
    response against the exact activated deployment. The application request may wake the app.

    Args:
        body (FirstGitPreviewOperation): An exact Git preview operation that a developer or
            assistant can resume.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        FirstGitPreview | Problem
    """

    return (
        await asyncio_detailed(
            client=client,
            body=body,
        )
    ).parsed
