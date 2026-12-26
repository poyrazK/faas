from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.ai_task_rollout import AITaskRollout
from ...models.ai_task_rollout_decision import AITaskRolloutDecision
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    rollout: UUID,
    *,
    body: AITaskRolloutDecision,
    idempotency_key: str | Unset = UNSET,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}
    if not isinstance(idempotency_key, Unset):
        headers["Idempotency-Key"] = idempotency_key

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/ai-rollouts/{rollout}/decision".format(
            slug=quote(str(slug), safe=""),
            rollout=quote(str(rollout), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> AITaskRollout | Problem | None:
    if response.status_code == 200:
        response_200 = AITaskRollout.from_dict(response.json())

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

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[AITaskRollout | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    rollout: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: AITaskRolloutDecision,
    idempotency_key: str | Unset = UNSET,
) -> Response[AITaskRollout | Problem]:
    """Promote a reviewed revision or stop new candidate assignments.

     Promote a reviewed revision or stop new candidate assignments. Requires MFA and deploy-write scope.

    Args:
        slug (str):
        rollout (UUID):
        idempotency_key (str | Unset):
        body (AITaskRolloutDecision): Decision to promote, hold or stop a task rollout.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AITaskRollout | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        rollout=rollout,
        body=body,
        idempotency_key=idempotency_key,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    rollout: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: AITaskRolloutDecision,
    idempotency_key: str | Unset = UNSET,
) -> AITaskRollout | Problem | None:
    """Promote a reviewed revision or stop new candidate assignments.

     Promote a reviewed revision or stop new candidate assignments. Requires MFA and deploy-write scope.

    Args:
        slug (str):
        rollout (UUID):
        idempotency_key (str | Unset):
        body (AITaskRolloutDecision): Decision to promote, hold or stop a task rollout.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AITaskRollout | Problem
    """

    return sync_detailed(
        slug=slug,
        rollout=rollout,
        client=client,
        body=body,
        idempotency_key=idempotency_key,
    ).parsed


async def asyncio_detailed(
    slug: str,
    rollout: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: AITaskRolloutDecision,
    idempotency_key: str | Unset = UNSET,
) -> Response[AITaskRollout | Problem]:
    """Promote a reviewed revision or stop new candidate assignments.

     Promote a reviewed revision or stop new candidate assignments. Requires MFA and deploy-write scope.

    Args:
        slug (str):
        rollout (UUID):
        idempotency_key (str | Unset):
        body (AITaskRolloutDecision): Decision to promote, hold or stop a task rollout.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AITaskRollout | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        rollout=rollout,
        body=body,
        idempotency_key=idempotency_key,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    rollout: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: AITaskRolloutDecision,
    idempotency_key: str | Unset = UNSET,
) -> AITaskRollout | Problem | None:
    """Promote a reviewed revision or stop new candidate assignments.

     Promote a reviewed revision or stop new candidate assignments. Requires MFA and deploy-write scope.

    Args:
        slug (str):
        rollout (UUID):
        idempotency_key (str | Unset):
        body (AITaskRolloutDecision): Decision to promote, hold or stop a task rollout.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AITaskRollout | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            rollout=rollout,
            client=client,
            body=body,
            idempotency_key=idempotency_key,
        )
    ).parsed
