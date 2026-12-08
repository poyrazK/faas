const { writeFileSync } = require("node:fs");

class GregaleReporter {
  printsToStdio() {
    return true;
  }

  onBegin(_config, suite) {
    this.suite = suite;
  }

  onEnd(result) {
    const tests = this.suite?.allTests() ?? [];
    const failed = tests.find(test => !test.ok());
    writeFileSync(process.env.GREGALE_PLAYWRIGHT_RESULT, JSON.stringify({
      passed: result.status === "passed" && tests.some(test => test.outcome() === "expected"),
      first_failure: failed?.title.slice(0, 120) ?? "",
    }));
  }
}

module.exports = GregaleReporter;
