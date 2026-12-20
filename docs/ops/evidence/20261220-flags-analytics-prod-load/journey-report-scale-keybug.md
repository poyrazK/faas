# TestFlagsAnalyticsLoad — scale-keybug (go test -v output)

```
journeys: target=https://api.gregale.dev apps=gregale.dev run=hu7jhb tier=full cli=/Users/poyrazk/.cache/gregale-e2e/cli/v0.1.18-rc.415-darwin-arm64/gregale
=== RUN   TestFlagsAnalyticsLoad
    flags_load_test.go:45: $ gregale flag list --project e2ej-hu7jhb-no-such-project  -> exit 4 in 679ms
journeys: account <owner email> plan=scale apps=98/100; running up to 2 test apps at once
=== RUN   TestFlagsAnalyticsLoad/deploy_project
    flags_experiments_test.go:139: $ gregale deploy --project --project-slug e2ej-hu7jhb-flagsload --path $TMPDIR/TestFlagsAnalyticsLoaddeploy_project807016176/001 --wait --timeout 20m0s --yes  -> exit 0 in 1m28.32s
    flags_experiments_test.go:146: $ gregale app e2ej-hu7jhb-flagsload-web --no-require-authn  -> exit 0 in 1.494s
    flags_experiments_test.go:148: e2ej-hu7jhb-flagsload-web serving after 1.701s
=== RUN   TestFlagsAnalyticsLoad/verified_customers
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-0 --name E2E flags customer 0  -> exit 0 in 849ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7jhb-flagsload-web --external-ref e2ej-flags-customer-0 --name e2ej-flags-customer-0  -> exit 0 in 814ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 7ea14a90-c60e-4209-b1ce-f2e9495e8f3b --consumer-id e23dbe4a-1d86-432d-b2d8-05b2a9f4d0f5  -> exit 0 in 835ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7jhb-flagsload-web e23dbe4a-1d86-432d-b2d8-05b2a9f4d0f5 --name e2ej-hu7jhb-flags-node-key-0 --scopes read  -> exit 0 in 775ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-1 --name E2E flags customer 1  -> exit 0 in 759ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7jhb-flagsload-web --external-ref e2ej-flags-customer-1 --name e2ej-flags-customer-1  -> exit 0 in 783ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 3e70492d-2bbf-4da4-9701-999b8c36ff3c --consumer-id f579ac60-c63c-4018-b24e-b973fcd155c4  -> exit 0 in 637ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7jhb-flagsload-web f579ac60-c63c-4018-b24e-b973fcd155c4 --name e2ej-hu7jhb-flags-node-key-1 --scopes read  -> exit 0 in 703ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-2 --name E2E flags customer 2  -> exit 0 in 708ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7jhb-flagsload-web --external-ref e2ej-flags-customer-2 --name e2ej-flags-customer-2  -> exit 0 in 751ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 2f1574e9-ba7a-4ccf-b685-7e0668ea89e2 --consumer-id d9c25ee7-1ae6-4205-bb8f-b76b200d808c  -> exit 0 in 710ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7jhb-flagsload-web d9c25ee7-1ae6-4205-bb8f-b76b200d808c --name e2ej-hu7jhb-flags-node-key-2 --scopes read  -> exit 0 in 711ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-3 --name E2E flags customer 3  -> exit 0 in 1.132s
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7jhb-flagsload-web --external-ref e2ej-flags-customer-3 --name e2ej-flags-customer-3  -> exit 0 in 1.285s
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 4e76e91d-4273-40aa-b838-95caa1dc0f7b --consumer-id 600d1cef-f02d-43e8-8a4c-69545f8c0be0  -> exit 0 in 997ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7jhb-flagsload-web 600d1cef-f02d-43e8-8a4c-69545f8c0be0 --name e2ej-hu7jhb-flags-node-key-3 --scopes read  -> exit 0 in 866ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-4 --name E2E flags customer 4  -> exit 0 in 803ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7jhb-flagsload-web --external-ref e2ej-flags-customer-4 --name e2ej-flags-customer-4  -> exit 0 in 869ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id c38e78d6-8f8f-4756-a923-9beae6b8d99c --consumer-id 09e5160d-e435-4cea-8aa5-19ec7579eac6  -> exit 0 in 719ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7jhb-flagsload-web 09e5160d-e435-4cea-8aa5-19ec7579eac6 --name e2ej-hu7jhb-flags-node-key-4 --scopes read  -> exit 0 in 939ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-5 --name E2E flags customer 5  -> exit 0 in 729ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7jhb-flagsload-web --external-ref e2ej-flags-customer-5 --name e2ej-flags-customer-5  -> exit 0 in 1.841s
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id cc413587-92bd-4621-acd5-e70877bdff48 --consumer-id 70f6493c-933b-489c-b41b-a50d5cab10c8  -> exit 0 in 820ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7jhb-flagsload-web 70f6493c-933b-489c-b41b-a50d5cab10c8 --name e2ej-hu7jhb-flags-node-key-5 --scopes read  -> exit 0 in 839ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-6 --name E2E flags customer 6  -> exit 0 in 910ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7jhb-flagsload-web --external-ref e2ej-flags-customer-6 --name e2ej-flags-customer-6  -> exit 0 in 837ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 9926b595-3fcf-4ce1-9f4b-d738f65e362c --consumer-id 2a4ef750-73fc-413a-b68f-ee8128a83a73  -> exit 0 in 933ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7jhb-flagsload-web 2a4ef750-73fc-413a-b68f-ee8128a83a73 --name e2ej-hu7jhb-flags-node-key-6 --scopes read  -> exit 0 in 866ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-7 --name E2E flags customer 7  -> exit 0 in 1.439s
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7jhb-flagsload-web --external-ref e2ej-flags-customer-7 --name e2ej-flags-customer-7  -> exit 0 in 1.108s
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 20d80f1e-1111-4960-9b63-57c6f54d450c --consumer-id a2dfbc4e-a376-4a9e-a6e6-5dbcf608d864  -> exit 0 in 1.012s
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7jhb-flagsload-web a2dfbc4e-a376-4a9e-a6e6-5dbcf608d864 --name e2ej-hu7jhb-flags-node-key-7 --scopes read  -> exit 0 in 1.349s
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-8 --name E2E flags customer 8  -> exit 0 in 1.126s
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7jhb-flagsload-web --external-ref e2ej-flags-customer-8 --name e2ej-flags-customer-8  -> exit 0 in 980ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id d239b00b-c8af-46f3-a206-ee316e64ca8a --consumer-id d427e5cf-3d8d-49bb-9b90-681d99615bb7  -> exit 0 in 918ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7jhb-flagsload-web d427e5cf-3d8d-49bb-9b90-681d99615bb7 --name e2ej-hu7jhb-flags-node-key-8 --scopes read  -> exit 0 in 817ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-9 --name E2E flags customer 9  -> exit 0 in 1.205s
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7jhb-flagsload-web --external-ref e2ej-flags-customer-9 --name e2ej-flags-customer-9  -> exit 0 in 1.036s
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 3339c9c0-4da3-4cb6-b22a-1acc2fcfc513 --consumer-id 3dda3c2e-db73-4a40-8463-62da0e10d744  -> exit 0 in 946ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7jhb-flagsload-web 3dda3c2e-db73-4a40-8463-62da0e10d744 --name e2ej-hu7jhb-flags-node-key-9 --scopes read  -> exit 0 in 1.288s
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-10 --name E2E flags customer 10  -> exit 0 in 995ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7jhb-flagsload-web --external-ref e2ej-flags-customer-10 --name e2ej-flags-customer-10  -> exit 0 in 1.245s
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 3da9dcb2-c1ad-4a99-939c-4c5e3e812191 --consumer-id b554f111-756a-4ded-aa59-0ac02606cada  -> exit 0 in 1.093s
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7jhb-flagsload-web b554f111-756a-4ded-aa59-0ac02606cada --name e2ej-hu7jhb-flags-node-key-10 --scopes read  -> exit 0 in 805ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-11 --name E2E flags customer 11  -> exit 0 in 825ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7jhb-flagsload-web --external-ref e2ej-flags-customer-11 --name e2ej-flags-customer-11  -> exit 0 in 1.179s
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 7ad1e90d-093c-4a16-b717-7b85917311e6 --consumer-id ac22e925-a503-46ef-9ce2-c590e2203e05  -> exit 0 in 1.099s
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7jhb-flagsload-web ac22e925-a503-46ef-9ce2-c590e2203e05 --name e2ej-hu7jhb-flags-node-key-11 --scopes read  -> exit 0 in 2.412s
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-12 --name E2E flags customer 12  -> exit 0 in 970ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7jhb-flagsload-web --external-ref e2ej-flags-customer-12 --name e2ej-flags-customer-12  -> exit 0 in 1.153s
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id c0d4342e-6330-4242-82fe-a3ee41f0def7 --consumer-id 1b78130a-b1a1-4727-aabe-abce87e8041a  -> exit 0 in 1.034s
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7jhb-flagsload-web 1b78130a-b1a1-4727-aabe-abce87e8041a --name e2ej-hu7jhb-flags-node-key-12 --scopes read  -> exit 0 in 1.004s
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-13 --name E2E flags customer 13  -> exit 0 in 918ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7jhb-flagsload-web --external-ref e2ej-flags-customer-13 --name e2ej-flags-customer-13  -> exit 0 in 1.122s
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id b5934139-c250-4a70-9a1b-c7f0c9fa6e8e --consumer-id 24a5c78c-c6b2-406f-8da9-c9d21a76fd26  -> exit 0 in 1.194s
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7jhb-flagsload-web 24a5c78c-c6b2-406f-8da9-c9d21a76fd26 --name e2ej-hu7jhb-flags-node-key-13 --scopes read  -> exit 0 in 1.095s
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-14 --name E2E flags customer 14  -> exit 0 in 914ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7jhb-flagsload-web --external-ref e2ej-flags-customer-14 --name e2ej-flags-customer-14  -> exit 0 in 940ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id 21af8659-a8b2-4a14-a1a0-7324c11fe17b --consumer-id 1e1207be-f1af-4292-acf9-c2641517b100  -> exit 0 in 748ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7jhb-flagsload-web 1e1207be-f1af-4292-acf9-c2641517b100 --name e2ej-hu7jhb-flags-node-key-14 --scopes read  -> exit 0 in 746ms
    flags_experiments_test.go:165: $ gregale api tenant add --external-ref e2ej-flags-customer-15 --name E2E flags customer 15  -> exit 0 in 647ms
    flags_experiments_test.go:166: $ gregale api consumer create e2ej-hu7jhb-flagsload-web --external-ref e2ej-flags-customer-15 --name e2ej-flags-customer-15  -> exit 0 in 713ms
    flags_experiments_test.go:170: $ gregale api tenant consumer link --id cda2137d-65fd-4828-bffc-32df20bc3a0c --consumer-id 8d867643-1b5b-46b9-8f50-6b6d243ed52a  -> exit 0 in 794ms
    flags_experiments_test.go:171: $ gregale api consumer key create e2ej-hu7jhb-flagsload-web 8d867643-1b5b-46b9-8f50-6b6d243ed52a --name e2ej-hu7jhb-flags-node-key-15 --scopes read  -> exit 0 in 661ms
    flags_experiments_test.go:181: a consumer key carries its verified customer after 180ms
=== RUN   TestFlagsAnalyticsLoad/create_variant_flag
    flags_experiments_test.go:198: $ gregale flag create checkout --variants legacy,new --owner e2e-journeys --project e2ej-hu7jhb-flagsload  -> exit 0 in 873ms
    flags_experiments_test.go:199: $ gregale flag rollout set checkout 100 --project e2ej-hu7jhb-flagsload  -> exit 0 in 1.119s
=== RUN   TestFlagsAnalyticsLoad/scale_out
    flags_load_test.go:159: $ gregale app scale e2ej-hu7jhb-flagsload-web --max-concurrency 20  -> exit 0 in 1.066s
    flags_load_test.go:165: $ gregale app scale e2ej-hu7jhb-flagsload-web --min 4  -> exit 0 in 1.414s
=== RUN   TestFlagsAnalyticsLoad/runtime_reads
    flags_load_test.go:229: $ gregale flag rollout set checkout 50 --project e2ej-hu7jhb-flagsload  -> exit 0 in 1.146s
    flags_load_test.go:231: $ gregale --json flag get --project e2ej-hu7jhb-flagsload  -> exit 0 in 751ms
    flags_load_test.go:254: runtime reads: 33375 requests from 1 instances, status map[200:33375], p95 689.817417ms, slowest instance to version 3: 1s
    flags_load_test.go:268: the reads reached 1 instance(s); the run needs several SDK clients at once
=== RUN   TestFlagsAnalyticsLoad/ingest_at_limit
    flags_load_test.go:348: $ gregale --json insight key create e2e-load --project e2ej-hu7jhb-flagsload  -> exit 0 in 1.32s
    flags_load_test.go:351: ingest at the limit: {Batches:1200 RatePerSec:19.940785946802333 Status:map[200:1200] Errors:0 Accepted:120000 Dropped:0 RetryAfter:0 IngestLimited:0 AcceptedRate:19.940785946802333}
    flags_export_test.go:49: $ gregale insight key delete 595042c4-940a-4804-92e0-e08581e2a937 --project e2ej-hu7jhb-flagsload  -> exit 0 in 1.189s
=== RUN   TestFlagsAnalyticsLoad/ingest_above_limit
    flags_load_test.go:368: ingest above the limit: {Batches:1915 RatePerSec:129.62402947921186 Status:map[401:10 429:1905] Errors:0 Accepted:0 Dropped:0 RetryAfter:1905 IngestLimited:0 AcceptedRate:0}
    flags_load_test.go:379: 10 batches with a valid key answered 401
    flags_load_test.go:382: 0 of 1905 429 answers came from the ingest key's limit (api_rate_limited)
=== RUN   TestFlagsAnalyticsLoad/counts_match
    flags_load_test.go:402: $ gregale --json insight event list load_ingest --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 1.119s
    flags_load_test.go:401: load_ingest series counts every accepted event after 1.821s
    flags_load_test.go:413: $ gregale insight export --event load_ingest --output $TMPDIR/TestFlagsAnalyticsLoadcounts_match3578935891/001/events.ndjson --project e2ej-hu7jhb-flagsload  -> exit 0 in 7.085s
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 829ms
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 1.307s
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 2.377s
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 1.346s
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 660ms
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 711ms
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 604ms
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 584ms
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 761ms
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 831ms
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 695ms
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 608ms
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 757ms
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 1.012s
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 573ms
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 590ms
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 589ms
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 600ms
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 797ms
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 717ms
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 695ms
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 1.119s
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 985ms
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 699ms
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 578ms
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 587ms
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 677ms
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 2.385s
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 991ms
    flags_load_test.go:402: $ gregale --json insight event list checkout_viewed --from 1d --project e2ej-hu7jhb-flagsload  -> exit 0 in 4.352s
    flags_load_test.go:401: checkout_viewed series counts every accepted event: not reached within 10m0s; last: series 33108, accepted 33375
=== RUN   TestFlagsAnalyticsLoad/quota_drops
    flags_load_test.go:465: read the month's quota: {Batches:1 RatePerSec:0.760563634695582 Status:map[401:1] Errors:0 Accepted:0 Dropped:0 RetryAfter:0 IngestLimited:0 AcceptedRate:0}
=== RUN   TestFlagsAnalyticsLoad/write_evidence
    flags_load_test.go:506: flags and analytics load result:
        {
          "instances_seen": 1,
          "runtime_reads": {
            "requests": 33375,
            "status": {
              "200": 33375
            },
            "transport_errors": 0,
            "p50_ms": 249,
            "p95_ms": 689,
            "p99_ms": 2294,
            "tracked": 33375,
            "old_config_version": 2,
            "new_config_version": 3,
            "slowest_instance_to_new_version": "1s",
            "instances_stale_after_bound": 0
          },
          "ingest_at_limit": {
            "batches": 1200,
            "sent_per_second": 19.940785946802333,
            "status": {
              "200": 1200
            },
            "transport_errors": 0,
            "events_accepted": 120000,
            "events_dropped": 0,
            "429_with_retry_after": 0,
            "429_ingest_limit": 0,
            "accepted_batches_per_second": 19.940785946802333
          },
          "ingest_above_limit": {
            "batches": 1915,
            "sent_per_second": 129.62402947921186,
            "status": {
              "401": 10,
              "429": 1905
            },
            "transport_errors": 0,
            "events_accepted": 0,
            "events_dropped": 0,
            "429_with_retry_after": 1905,
            "429_ingest_limit": 0,
            "accepted_batches_per_second": 0
          },
          "counts": {
            "load_ingest": [
              120000,
              120000,
              120000
            ]
          }
        }
=== NAME  TestFlagsAnalyticsLoad
    flags_load_test.go:50: $ gregale project delete e2ej-hu7jhb-flagsload --yes  -> exit 0 in 1.035s
    function_calls_test.go:102: $ gregale app delete e2ej-hu7jhb-flagsload-web --yes  -> exit 0 in 893ms
--- FAIL: TestFlagsAnalyticsLoad (1043.00s)
    --- PASS: TestFlagsAnalyticsLoad/deploy_project (91.60s)
    --- PASS: TestFlagsAnalyticsLoad/verified_customers (62.81s)
    --- PASS: TestFlagsAnalyticsLoad/create_variant_flag (1.99s)
    --- PASS: TestFlagsAnalyticsLoad/scale_out (2.48s)
    --- FAIL: TestFlagsAnalyticsLoad/runtime_reads (181.51s)
    --- PASS: TestFlagsAnalyticsLoad/ingest_at_limit (62.69s)
    --- FAIL: TestFlagsAnalyticsLoad/ingest_above_limit (15.15s)
    --- FAIL: TestFlagsAnalyticsLoad/counts_match (619.06s)
    --- FAIL: TestFlagsAnalyticsLoad/quota_drops (1.31s)
    --- PASS: TestFlagsAnalyticsLoad/write_evidence (0.00s)
FAIL
```
