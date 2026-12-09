package api

import (
	"context"
	"net/url"
)

func (c *Client) GetAppReleaseReview(ctx context.Context, slug string) (AppReleaseReview, error) {
	var out AppReleaseReview
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/release-review", nil, &out)
}

func (c *Client) GetAppReleaseReviewInEnvironment(ctx context.Context, slug, environment string) (AppReleaseReview, error) {
	var out AppReleaseReview
	if !ValidProjectEnvironmentSlug(environment) {
		return out, ErrValidation("invalid project environment")
	}
	return out, c.do(ctx, "GET", "/v1/apps/"+url.PathEscape(slug)+"/release-review?environment="+url.QueryEscape(environment), nil, &out)
}

func (c *Client) GetAppHealthInEnvironment(ctx context.Context, slug, environment string) (AppHealthResponse, error) {
	var out AppHealthResponse
	if !ValidProjectEnvironmentSlug(environment) {
		return out, ErrValidation("invalid project environment")
	}
	return out, c.do(ctx, "GET", "/v1/apps/"+url.PathEscape(slug)+"/health?environment="+url.QueryEscape(environment), nil, &out)
}

func (c *Client) PatchDeploymentTrafficReviewed(ctx context.Context, id, serving string, review AppReleaseReview) (DeploymentResponse, error) {
	return c.patchDeploymentTrafficReviewed(ctx, id, serving, review, nil)
}

func (c *Client) PatchDeploymentTrafficReviewedWithIncidentRepair(ctx context.Context, id, serving string, review AppReleaseReview, repair ProductionRepairVerificationTarget) (DeploymentResponse, error) {
	return c.PatchDeploymentTrafficReviewedWithRepair(ctx, id, serving, review, repair)
}

func (c *Client) PatchDeploymentTrafficReviewedWithRepair(ctx context.Context, id, serving string, review AppReleaseReview, repair ProductionRepairVerificationTarget) (DeploymentResponse, error) {
	return c.patchDeploymentTrafficReviewed(ctx, id, serving, review, &repair)
}

func (c *Client) PatchDeploymentTrafficReviewedWithPreviewRoute(ctx context.Context, id, serving string, review AppReleaseReview, route StagedPreviewPromotion) (DeploymentResponse, error) {
	request := UpdateDeploymentTrafficRequest{
		TrafficPercent: 100, ExpectedServingDeploymentID: &serving, ExpectedReview: &review, StagedPreviewRoute: &route,
	}
	var out DeploymentResponse
	return out, c.doWithHeaders(ctx, "PATCH", "/v1/deployments/"+url.PathEscape(id)+"/traffic", request, &out, deploymentPromotionHeaders(ctx))
}

func (c *Client) patchDeploymentTrafficReviewed(ctx context.Context, id, serving string, review AppReleaseReview, repair *ProductionRepairVerificationTarget) (DeploymentResponse, error) {
	request := UpdateDeploymentTrafficRequest{TrafficPercent: 100, ExpectedServingDeploymentID: &serving, ExpectedReview: &review}
	request.SetQueuedRepair(repair)
	var out DeploymentResponse
	return out, c.doWithHeaders(ctx, "PATCH", "/v1/deployments/"+url.PathEscape(id)+"/traffic", request, &out, deploymentPromotionHeaders(ctx))
}
