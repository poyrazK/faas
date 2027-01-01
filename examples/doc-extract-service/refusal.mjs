/** An error the caller can fix. Its message goes in the answer, which is free. */
export class Refusal extends Error {
  constructor(status, message) {
    super(message);
    this.status = status;
  }
}
