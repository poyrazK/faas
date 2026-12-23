from http import HTTPStatus
from typing import Any

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.deployment_response import DeploymentResponse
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
        "url": "/v1/first-git-previews/apply",
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> DeploymentResponse | FirstGitPreview | Problem | None:
    if response.status_code == 200:
        response_200 = FirstGitPreview.from_dict(response.json())

        return response_200

    if response.status_code == 202:
        response_202 = DeploymentResponse.from_dict(response.json())

        return response_202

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
) -> Response[DeploymentResponse | FirstGitPreview | Problem]:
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
) -> Response[DeploymentResponse | FirstGitPreview | Problem]:
    """Apply the reviewed preview, production stage, or first activation.

     Requires account-wide deploy access and a current signed review for this account. When a preview key
    is missing, secret request access lets the caller obtain a signed-in owner entry link. Apply the
    same operation again after the owner sets the test value. Set stage_production to stage a verified
    repository preview's commit in the default production scope with zero traffic. Set
    activate_production with the signed activation_review to publish the exact staged production release
    after approval. Retries recover the exact accepted deployment or activation.

    Args:
        body (FirstGitPreviewOperation): An exact Git preview operation that a developer or
            assistant can resume.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DeploymentResponse | FirstGitPreview | Problem]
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
) -> DeploymentResponse | FirstGitPreview | Problem | None:
    """Apply the reviewed preview, production stage, or first activation.

     Requires account-wide deploy access and a current signed review for this account. When a preview key
    is missing, secret request access lets the caller obtain a signed-in owner entry link. Apply the
    same operation again after the owner sets the test value. Set stage_production to stage a verified
    repository preview's commit in the default production scope with zero traffic. Set
    activate_production with the signed activation_review to publish the exact staged production release
    after approval. Retries recover the exact accepted deployment or activation.

    Args:
        body (FirstGitPreviewOperation): An exact Git preview operation that a developer or
            assistant can resume.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DeploymentResponse | FirstGitPreview | Problem
    """

    return sync_detailed(
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    *,
    client: AuthenticatedClient | Client,
    body: FirstGitPreviewOperation,
) -> Response[DeploymentResponse | FirstGitPreview | Problem]:
    """Apply the reviewed preview, production stage, or first activation.

     Requires account-wide deploy access and a current signed review for this account. When a preview key
    is missing, secret request access lets the caller obtain a signed-in owner entry link. Apply the
    same operation again after the owner sets the test value. Set stage_production to stage a verified
    repository preview's commit in the default production scope with zero traffic. Set
    activate_production with the signed activation_review to publish the exact staged production release
    after approval. Retries recover the exact accepted deployment or activation.

    Args:
        body (FirstGitPreviewOperation): An exact Git preview operation that a developer or
            assistant can resume.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[DeploymentResponse | FirstGitPreview | Problem]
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
) -> DeploymentResponse | FirstGitPreview | Problem | None:
    """Apply the reviewed preview, production stage, or first activation.

     Requires account-wide deploy access and a current signed review for this account. When a preview key
    is missing, secret request access lets the caller obtain a signed-in owner entry link. Apply the
    same operation again after the owner sets the test value. Set stage_production to stage a verified
    repository preview's commit in the default production scope with zero traffic. Set
    activate_production with the signed activation_review to publish the exact staged production release
    after approval. Retries recover the exact accepted deployment or activation.

    Args:
        body (FirstGitPreviewOperation): An exact Git preview operation that a developer or
            assistant can resume.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        DeploymentResponse | FirstGitPreview | Problem
    """

    return (
        await asyncio_detailed(
            client=client,
            body=body,
        )
    ).parsed
