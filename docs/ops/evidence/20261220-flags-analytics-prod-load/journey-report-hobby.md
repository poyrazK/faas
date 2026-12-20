# TestFlagsAnalyticsLoad — hobby (go test -v output)

```
journeys: target=https://api.gregale.dev apps=gregale.dev run=hu7kgg tier=full cli=/Users/poyrazk/.cache/gregale-e2e/cli/v0.1.18-rc.415-darwin-arm64/gregale
=== RUN   TestFlagsAnalyticsLoad
    flags_load_test.go:45: $ gregale flag list --project e2ej-hu7kgg-no-such-project  -> exit 4 in 517ms
journeys: account journey-hobby@gregale.invalid plan=hobby apps=0/5; running up to 5 test apps at once
=== RUN   TestFlagsAnalyticsLoad/deploy_project
    flags_experiments_test.go:139: $ gregale deploy --project --project-slug e2ej-hu7kgg-flagsload --path $TMPDIR/TestFlagsAnalyticsLoaddeploy_project371039918/001 --wait --timeout 20m0s --yes  -> exit 0 in 1m27.936s
    flags_experiments_test.go:146: $ gregale app e2ej-hu7kgg-flagsload-web --no-require-authn  -> exit 0 in 679ms
    flags_experiments_test.go:148: e2ej-hu7kgg-flagsload-web serving after 564ms
=== RUN   TestFlagsAnalyticsLoad/verified_customers
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-0 --name E2E flags customer 0  -> exit 0 in 527ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7kgg-flagsload-web --external-ref e2ej-flags-customer-0 --name e2ej-flags-customer-0  -> exit 0 in 1.163s
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 1eca7958-8f00-4a6d-942b-9f4dee06a62a --consumer-id 27216745-4d1a-422f-9c66-5d8bbb7c7945  -> exit 0 in 498ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7kgg-flagsload-web 27216745-4d1a-422f-9c66-5d8bbb7c7945 --name e2ej-hu7kgg-flags-node-key-0 --scopes read  -> exit 0 in 588ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-1 --name E2E flags customer 1  -> exit 0 in 539ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7kgg-flagsload-web --external-ref e2ej-flags-customer-1 --name e2ej-flags-customer-1  -> exit 0 in 519ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 7973841c-4b0d-45ff-9e56-61c54569751a --consumer-id 180b675e-2589-40cf-9eaf-80b5d11b32e6  -> exit 0 in 598ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7kgg-flagsload-web 180b675e-2589-40cf-9eaf-80b5d11b32e6 --name e2ej-hu7kgg-flags-node-key-1 --scopes read  -> exit 0 in 531ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-2 --name E2E flags customer 2  -> exit 0 in 524ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7kgg-flagsload-web --external-ref e2ej-flags-customer-2 --name e2ej-flags-customer-2  -> exit 0 in 503ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 3b86db14-fc86-4962-9620-214c5ad8f885 --consumer-id 3dd3c0af-9205-4348-803b-104a504d4bea  -> exit 0 in 602ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7kgg-flagsload-web 3dd3c0af-9205-4348-803b-104a504d4bea --name e2ej-hu7kgg-flags-node-key-2 --scopes read  -> exit 0 in 508ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-3 --name E2E flags customer 3  -> exit 0 in 573ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7kgg-flagsload-web --external-ref e2ej-flags-customer-3 --name e2ej-flags-customer-3  -> exit 0 in 663ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 637ef870-f0a4-483b-b255-216b40ef63e9 --consumer-id 84dfa25b-d16e-4aa6-b3a5-99150148de19  -> exit 0 in 543ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7kgg-flagsload-web 84dfa25b-d16e-4aa6-b3a5-99150148de19 --name e2ej-hu7kgg-flags-node-key-3 --scopes read  -> exit 0 in 534ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-4 --name E2E flags customer 4  -> exit 0 in 709ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7kgg-flagsload-web --external-ref e2ej-flags-customer-4 --name e2ej-flags-customer-4  -> exit 0 in 522ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id bcc35b88-7c3c-44d1-b9a0-eade50e49401 --consumer-id 046a0fbf-ec77-421e-b1c1-581a574c8eb4  -> exit 0 in 544ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7kgg-flagsload-web 046a0fbf-ec77-421e-b1c1-581a574c8eb4 --name e2ej-hu7kgg-flags-node-key-4 --scopes read  -> exit 0 in 517ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-5 --name E2E flags customer 5  -> exit 0 in 709ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7kgg-flagsload-web --external-ref e2ej-flags-customer-5 --name e2ej-flags-customer-5  -> exit 0 in 561ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id c4004000-41e0-4152-a203-5461fb6ea8b5 --consumer-id f9939a44-d878-4a22-99fa-ef3d0e267ad0  -> exit 0 in 614ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7kgg-flagsload-web f9939a44-d878-4a22-99fa-ef3d0e267ad0 --name e2ej-hu7kgg-flags-node-key-5 --scopes read  -> exit 0 in 523ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-6 --name E2E flags customer 6  -> exit 0 in 559ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7kgg-flagsload-web --external-ref e2ej-flags-customer-6 --name e2ej-flags-customer-6  -> exit 0 in 524ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 19ce9e10-1106-40cb-819c-681a98a697f9 --consumer-id 45c6ee9c-cd50-4caf-ad5a-772dcc2a1d1d  -> exit 0 in 500ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7kgg-flagsload-web 45c6ee9c-cd50-4caf-ad5a-772dcc2a1d1d --name e2ej-hu7kgg-flags-node-key-6 --scopes read  -> exit 0 in 521ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-7 --name E2E flags customer 7  -> exit 0 in 524ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7kgg-flagsload-web --external-ref e2ej-flags-customer-7 --name e2ej-flags-customer-7  -> exit 0 in 517ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 658fa9d8-bb0e-406b-8be2-dd1105b3131b --consumer-id a8574a81-5dc9-4c15-8bde-2dac579104fa  -> exit 0 in 537ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7kgg-flagsload-web a8574a81-5dc9-4c15-8bde-2dac579104fa --name e2ej-hu7kgg-flags-node-key-7 --scopes read  -> exit 0 in 583ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-8 --name E2E flags customer 8  -> exit 0 in 511ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7kgg-flagsload-web --external-ref e2ej-flags-customer-8 --name e2ej-flags-customer-8  -> exit 0 in 516ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 8a110d6a-cf57-4a09-9ec9-b878f859b950 --consumer-id 7a513885-c0f9-455f-bfb7-30de8b9bde3c  -> exit 0 in 523ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7kgg-flagsload-web 7a513885-c0f9-455f-bfb7-30de8b9bde3c --name e2ej-hu7kgg-flags-node-key-8 --scopes read  -> exit 0 in 522ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-9 --name E2E flags customer 9  -> exit 0 in 528ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7kgg-flagsload-web --external-ref e2ej-flags-customer-9 --name e2ej-flags-customer-9  -> exit 0 in 531ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id a9275909-44a6-4362-a115-4e0a51d40920 --consumer-id 944fdc08-a29f-4a7e-bb1e-3a6fc367ce9a  -> exit 0 in 531ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7kgg-flagsload-web 944fdc08-a29f-4a7e-bb1e-3a6fc367ce9a --name e2ej-hu7kgg-flags-node-key-9 --scopes read  -> exit 0 in 515ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-10 --name E2E flags customer 10  -> exit 0 in 556ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7kgg-flagsload-web --external-ref e2ej-flags-customer-10 --name e2ej-flags-customer-10  -> exit 0 in 546ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id dda2a05c-b0d1-4cce-aae8-10067e4f585c --consumer-id 0850fef6-2e2f-4de2-baaf-499dd0bc2337  -> exit 0 in 497ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7kgg-flagsload-web 0850fef6-2e2f-4de2-baaf-499dd0bc2337 --name e2ej-hu7kgg-flags-node-key-10 --scopes read  -> exit 0 in 503ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-11 --name E2E flags customer 11  -> exit 0 in 528ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7kgg-flagsload-web --external-ref e2ej-flags-customer-11 --name e2ej-flags-customer-11  -> exit 0 in 510ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id d06b168a-b814-4f03-8d93-3e433783887c --consumer-id 0f41b6c4-a6d7-4f5f-8c67-b908fdab472c  -> exit 0 in 569ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7kgg-flagsload-web 0f41b6c4-a6d7-4f5f-8c67-b908fdab472c --name e2ej-hu7kgg-flags-node-key-11 --scopes read  -> exit 0 in 500ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-12 --name E2E flags customer 12  -> exit 0 in 533ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7kgg-flagsload-web --external-ref e2ej-flags-customer-12 --name e2ej-flags-customer-12  -> exit 0 in 536ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id c2df626b-2430-469a-912e-5143bc4a07e9 --consumer-id 46ce0ad4-e475-48da-9de1-ecd5501a73a6  -> exit 0 in 577ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7kgg-flagsload-web 46ce0ad4-e475-48da-9de1-ecd5501a73a6 --name e2ej-hu7kgg-flags-node-key-12 --scopes read  -> exit 0 in 513ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-13 --name E2E flags customer 13  -> exit 0 in 528ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7kgg-flagsload-web --external-ref e2ej-flags-customer-13 --name e2ej-flags-customer-13  -> exit 0 in 521ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id ddd62486-62a9-4181-8fe2-d67063fd7b60 --consumer-id 62838567-3e3e-4a75-b819-6d7642a39d6f  -> exit 0 in 512ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7kgg-flagsload-web 62838567-3e3e-4a75-b819-6d7642a39d6f --name e2ej-hu7kgg-flags-node-key-13 --scopes read  -> exit 0 in 492ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-14 --name E2E flags customer 14  -> exit 0 in 519ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7kgg-flagsload-web --external-ref e2ej-flags-customer-14 --name e2ej-flags-customer-14  -> exit 0 in 504ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 0818d681-fb85-436b-b695-52b7aa41ff2a --consumer-id b125a38d-0e01-4183-8bb6-ced80449e4dd  -> exit 0 in 777ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7kgg-flagsload-web b125a38d-0e01-4183-8bb6-ced80449e4dd --name e2ej-hu7kgg-flags-node-key-14 --scopes read  -> exit 0 in 485ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-15 --name E2E flags customer 15  -> exit 0 in 508ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7kgg-flagsload-web --external-ref e2ej-flags-customer-15 --name e2ej-flags-customer-15  -> exit 0 in 508ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 89b93488-d4c3-4147-9517-4b90433e9913 --consumer-id 54cb9f70-a050-4f34-b07d-51af6f8a00b4  -> exit 0 in 559ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7kgg-flagsload-web 54cb9f70-a050-4f34-b07d-51af6f8a00b4 --name e2ej-hu7kgg-flags-node-key-15 --scopes read  -> exit 0 in 509ms
    flags_experiments_test.go:181: a consumer key carries its verified customer after 167ms
=== RUN   TestFlagsAnalyticsLoad/create_variant_flag
    flags_experiments_test.go:198: $ gregale flag create checkout --variants legacy,new --owner e2e-journeys --project e2ej-hu7kgg-flagsload  -> exit 0 in 688ms
    flags_experiments_test.go:199: $ gregale flag rollout set checkout 100 --project e2ej-hu7kgg-flagsload  -> exit 0 in 659ms
=== RUN   TestFlagsAnalyticsLoad/scale_out
    flags_load_test.go:163: $ gregale app scale e2ej-hu7kgg-flagsload-web --max-concurrency 20  -> exit 6 in 499ms
    flags_load_test.go:165: app scale --max-concurrency 20: Concurrency over plan limit (plan_limit_concurrency): hobby plan caps max_concurrency at 2; requested 20. (the plan's ceiling applies)
    flags_load_test.go:169: $ gregale app scale e2ej-hu7kgg-flagsload-web --min 4  -> exit 1 in 537ms
    flags_load_test.go:170: app scale --min 4: Invalid min_instances (invalid_min_instances): min_instances must be in [0, 2] (plan max_concurrency); got 4. (the plan's ceiling applies)
=== RUN   TestFlagsAnalyticsLoad/runtime_reads
    flags_load_test.go:236: $ gregale flag rollout set checkout 50 --project e2ej-hu7kgg-flagsload  -> exit 0 in 705ms
    flags_load_test.go:238: $ gregale --json flag get --project e2ej-hu7kgg-flagsload  -> exit 0 in 499ms
    flags_load_test.go:264: runtime reads: 15635 requests from 1 instances, status map[200:14012 429:1623], p95 2.142085584s, slowest instance to version 3: 2s, SDK dropped 0 of 14012 tracked
    flags_load_test.go:283: the reads reached 1 instance(s); the run needs several SDK clients at once
=== RUN   TestFlagsAnalyticsLoad/ingest_at_limit
    flags_load_test.go:365: $ gregale --json insight key create e2e-load --project e2ej-hu7kgg-flagsload  -> exit 0 in 524ms
    flags_load_test.go:368: ingest at the limit: {Batches:1200 RatePerSec:19.94478505086202 Status:map[200:1200] Errors:0 Accepted:85988 Dropped:34012 RetryAfter:0 IngestLimited:0 AcceptedRate:19.94478505086202}
=== RUN   TestFlagsAnalyticsLoad/ingest_above_limit
    flags_load_test.go:385: ingest above the limit: {Batches:1992 RatePerSec:152.4789677743504 Status:map[200:296 429:1696] Errors:0 Accepted:0 Dropped:29600 RetryAfter:1696 IngestLimited:1696 AcceptedRate:22.657517299803068}
=== RUN   TestFlagsAnalyticsLoad/counts_match
    flags_load_test.go:421: $ gregale --json insight event list load_ingest --from 1d --project e2ej-hu7kgg-flagsload  -> exit 0 in 624ms
    flags_load_test.go:420: load_ingest series counts every accepted event after 624ms
    flags_load_test.go:432: $ gregale insight export --event load_ingest --output $TMPDIR/TestFlagsAnalyticsLoadcounts_match549530889/001/events.ndjson --project e2ej-hu7kgg-flagsload  -> exit 0 in 5.549s
    flags_load_test.go:421: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7kgg-flagsload  -> exit 0 in 531ms
    flags_load_test.go:420: checkout_viewed series counts every accepted event after 531ms
    flags_load_test.go:432: $ gregale insight export --event checkout_viewed --output $TMPDIR/TestFlagsAnalyticsLoadcounts_match549530889/002/events.ndjson --project e2ej-hu7kgg-flagsload  -> exit 0 in 1.531s
=== RUN   TestFlagsAnalyticsLoad/quota_drops
    flags_load_test.go:514: $ gregale insight export --event load_over_quota --output $TMPDIR/TestFlagsAnalyticsLoadquota_drops2260274352/001/events.ndjson --project e2ej-hu7kgg-flagsload  -> exit 0 in 506ms
=== RUN   TestFlagsAnalyticsLoad/write_evidence
    flags_load_test.go:525: flags and analytics load result:
        {
          "instances_seen": 1,
          "runtime_reads": {
            "requests": 15635,
            "status": {
              "200": 14012,
              "429": 1623
            },
            "transport_errors": 0,
            "p50_ms": 385,
            "p95_ms": 2142,
            "p99_ms": 2196,
            "tracked": 14012,
            "sdk_dropped": 0,
            "old_config_version": 2,
            "new_config_version": 3,
            "slowest_instance_to_new_version": "2s",
            "instances_stale_after_bound": 0
          },
          "ingest_at_limit": {
            "batches": 1200,
            "sent_per_second": 19.94478505086202,
            "status": {
              "200": 1200
            },
            "transport_errors": 0,
            "events_accepted": 85988,
            "events_dropped": 34012,
            "429_with_retry_after": 0,
            "429_ingest_limit": 0,
            "accepted_batches_per_second": 19.94478505086202
          },
          "ingest_above_limit": {
            "batches": 1992,
            "sent_per_second": 152.4789677743504,
            "status": {
              "200": 296,
              "429": 1696
            },
            "transport_errors": 0,
            "events_accepted": 0,
            "events_dropped": 29600,
            "429_with_retry_after": 1696,
            "429_ingest_limit": 1696,
            "accepted_batches_per_second": 22.657517299803068
          },
          "counts": {
            "checkout_viewed": [
              14012,
              14012,
              14012
            ],
            "load_ingest": [
              85988,
              85988,
              85988
            ]
          },
          "quota": {
            "month_limit": 100000,
            "events_sent_to_reach_quota": 0,
            "events_dropped_for_quota": 100,
            "month_dropped_after": 64812,
            "dropped_events_exported": 0
          }
        }
=== NAME  TestFlagsAnalyticsLoad
    flags_export_test.go:58: $ gregale insight key delete b85e6ddd-494f-4315-bb92-4e88c44087aa --project e2ej-hu7kgg-flagsload  -> exit 0 in 489ms
    flags_load_test.go:50: $ gregale project delete e2ej-hu7kgg-flagsload --yes  -> exit 0 in 727ms
    function_calls_test.go:102: $ gregale app delete e2ej-hu7kgg-flagsload-web --yes  -> exit 0 in 583ms
--- FAIL: TestFlagsAnalyticsLoad (396.39s)
    --- PASS: TestFlagsAnalyticsLoad/deploy_project (89.19s)
    --- PASS: TestFlagsAnalyticsLoad/verified_customers (35.61s)
    --- PASS: TestFlagsAnalyticsLoad/create_variant_flag (1.35s)
    --- PASS: TestFlagsAnalyticsLoad/scale_out (1.04s)
    --- FAIL: TestFlagsAnalyticsLoad/runtime_reads (180.84s)
    --- PASS: TestFlagsAnalyticsLoad/ingest_at_limit (60.69s)
    --- PASS: TestFlagsAnalyticsLoad/ingest_above_limit (13.06s)
    --- PASS: TestFlagsAnalyticsLoad/counts_match (8.25s)
    --- PASS: TestFlagsAnalyticsLoad/quota_drops (3.00s)
    --- PASS: TestFlagsAnalyticsLoad/write_evidence (0.00s)
FAIL
```
