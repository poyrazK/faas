/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * An existing enabled app webhook in the reviewed project subscribed to the requested first-run event.
 */
export type BackupScheduleFirstRunWebhookRef = {
  /**
   * Slug of the application that owns the selected webhook receiver.
   */
  app: string;
  /**
   * Webhook UUID. Requests accept compact and hyphenated forms, and the receipt uses the hyphenated form.
   */
  webhook_id: string;
};

