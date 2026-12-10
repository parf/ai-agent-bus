# Bedrock proxy

📌 **TL;DR:** A standard-library Python proxy for Amazon Bedrock: two runner-kept processes read its inbox through the bundled Python client.
They sign Converse and model-list requests with the AWS keys from the record's own Secret, read at start.

See [calls and installation](../../../docs/agents/bedrock.md#try-this-first).
Tests use only a loopback fake provider, with external connections refused.
