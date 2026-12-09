from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.promotion_repair_submission import PromotionRepairSubmission
from ...models.repair_submission_apply import RepairSubmissionApply
from ...types import Response


def _get_kwargs(
    slug: str,
    attempt_id: str,
    *,
    body: RepairSubmissionApply,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/deployment-promotions/{attempt_id}/repair-submission/apply".format(
            slug=quote(str(slug), safe=""),
            attempt_id=quote(str(attempt_id), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | PromotionRepairSubmission | None:
    if response.status_code == 200:
        response_200 = PromotionRepairSubmission.from_dict(response.json())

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

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | PromotionRepairSubmission]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    attempt_id: str,
    *,
    client: AuthenticatedClient | Client,
    body: RepairSubmissionApply,
) -> Response[Problem | PromotionRepairSubmission]:
    """Publish the exact approved repair review as a GitHub draft.

     Agent writes use the existing approval gate. GitHub requires pull request write access and, for
    managed branches, contents write access.

    Args:
        slug (str):
        attempt_id (str):
        body (RepairSubmissionApply): Apply the exact approved repair draft review.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | PromotionRepairSubmission]
    """

    kwargs = _get_kwargs(
        slug=slug,
        attempt_id=attempt_id,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    attempt_id: str,
    *,
    client: AuthenticatedClient | Client,
    body: RepairSubmissionApply,
) -> Problem | PromotionRepairSubmission | None:
    """Publish the exact approved repair review as a GitHub draft.

     Agent writes use the existing approval gate. GitHub requires pull request write access and, for
    managed branches, contents write access.

    Args:
        slug (str):
        attempt_id (str):
        body (RepairSubmissionApply): Apply the exact approved repair draft review.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | PromotionRepairSubmission
    """

    return sync_detailed(
        slug=slug,
        attempt_id=attempt_id,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    attempt_id: str,
    *,
    client: AuthenticatedClient | Client,
    body: RepairSubmissionApply,
) -> Response[Problem | PromotionRepairSubmission]:
    """Publish the exact approved repair review as a GitHub draft.

     Agent writes use the existing approval gate. GitHub requires pull request write access and, for
    managed branches, contents write access.

    Args:
        slug (str):
        attempt_id (str):
        body (RepairSubmissionApply): Apply the exact approved repair draft review.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | PromotionRepairSubmission]
    """

    kwargs = _get_kwargs(
        slug=slug,
        attempt_id=attempt_id,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    attempt_id: str,
    *,
    client: AuthenticatedClient | Client,
    body: RepairSubmissionApply,
) -> Problem | PromotionRepairSubmission | None:
    """Publish the exact approved repair review as a GitHub draft.

     Agent writes use the existing approval gate. GitHub requires pull request write access and, for
    managed branches, contents write access.

    Args:
        slug (str):
        attempt_id (str):
        body (RepairSubmissionApply): Apply the exact approved repair draft review.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | PromotionRepairSubmission
    """

    return (
        await asyncio_detailed(
            slug=slug,
            attempt_id=attempt_id,
            client=client,
            body=body,
        )
    ).parsed
