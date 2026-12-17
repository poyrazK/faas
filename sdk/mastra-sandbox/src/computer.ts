// Mastra's computer-use tools over a Gregale desktop session (the desktop
// preset, Pro and Scale). Each call runs gregale-desktop in the session
// through @gregale/sandbox-e2b's Desktop; key names such as Enter, Tab or
// ctrl are mapped there, and a chord comes as an array (['ctrl', 's']).

import type { ComputerPosition, ComputerScreenshot, ComputerScreenSize, SandboxComputer } from '@mastra/core/workspace';
import type { Desktop } from '@gregale/sandbox-e2b';

export class GregaleComputer implements SandboxComputer {
  readonly #desktop: () => Promise<Desktop>;

  /** desktop answers the running desktop session, starting the sandbox if needed. */
  constructor(desktop: () => Promise<Desktop>) {
    this.#desktop = desktop;
  }

  async screenshot(): Promise<ComputerScreenshot> {
    return { data: await (await this.#desktop()).screenshot(), mediaType: 'image/png' };
  }

  async leftClick(x: number, y: number): Promise<void> {
    await (await this.#desktop()).leftClick(x, y);
  }

  async rightClick(x: number, y: number): Promise<void> {
    await (await this.#desktop()).rightClick(x, y);
  }

  async doubleClick(x: number, y: number): Promise<void> {
    await (await this.#desktop()).doubleClick(x, y);
  }

  async moveMouse(x: number, y: number): Promise<void> {
    await (await this.#desktop()).moveMouse(x, y);
  }

  async drag(from: ComputerPosition, to: ComputerPosition): Promise<void> {
    await (await this.#desktop()).drag([from.x, from.y], [to.x, to.y]);
  }

  async scroll(direction: 'up' | 'down', amount: number): Promise<void> {
    await (await this.#desktop()).scroll(direction, amount);
  }

  async type(text: string): Promise<void> {
    await (await this.#desktop()).write(text);
  }

  async press(key: string | string[]): Promise<void> {
    await (await this.#desktop()).press(key);
  }

  async getScreenSize(): Promise<ComputerScreenSize> {
    return await (await this.#desktop()).getScreenSize();
  }

  async getCursorPosition(): Promise<ComputerPosition> {
    return await (await this.#desktop()).getCursorPosition();
  }

  /**
   * The desktop's view-only live view (noVNC). The URL carries the view's
   * short-lived preview token, which opens no other port; treat it as a
   * credential until it expires.
   */
  async streamUrl(): Promise<string | null> {
    const desktop = await this.#desktop();
    await desktop.stream.start();
    return await desktop.stream.getUrl({ viewOnly: true });
  }
}
