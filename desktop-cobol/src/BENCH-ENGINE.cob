       IDENTIFICATION DIVISION.
       PROGRAM-ID. FPBENCHMICRO.
       DATA DIVISION.
       WORKING-STORAGE SECTION.
       COPY "FLOWPILOT-TYPES.cpy".
       77  I                        PIC S9(9) COMP-5.
       77  RC                       PIC S9(9) COMP-5.
       77  TI                       PIC S9(9) COMP-5.
       77  PI                       PIC S9(9) COMP-5.
       77  T0-NS                    PIC S9(18) COMP-5.
       77  T1-NS                    PIC S9(18) COMP-5.
       77  T2-NS                    PIC S9(18) COMP-5.
       77  DB-MS                    COMP-2.
       77  LEASE-MS                 COMP-2.
       77  W-COUNT                  PIC S9(9) COMP-5.
       77  W-UNIQ-ONE               PIC S9(9) COMP-5 VALUE 1.
       77  W-PX-CNT                 PIC S9(9) COMP-5 VALUE 100.
       77  W-OK-ONE                 PIC S9(9) COMP-5 VALUE 1.
       77  W-PID-DUM                PIC S9(9) COMP-5 VALUE 100.
       77  W-MS-DUM                 PIC S9(9) COMP-5 VALUE 1.
       77  W-MS-DUM2                PIC S9(9) COMP-5 VALUE 1.
       77  W-BID                    PIC X(48) VALUE "cobol-micro-batch".
       77  W-BNAME                  PIC X(64) VALUE "cobol-micro".
       77  W-URL-BASE               PIC X(256) VALUE "http://127.0.0.1:8080/ub-".
       77  W-GEO                    PIC X(16) VALUE "US".
       77  W-ID                     PIC X(48).
       77  W-NAME                   PIC X(64).
       77  W-URL                    PIC X(256).
       77  W-WSEL                   PIC X(64) VALUE "#out".
       77  W-ESEL                   PIC X(64) VALUE "#out".
       77  W-SRV                    PIC X(128).
       77  W-PRO                    PIC X(16).
       77  W-USR                    PIC X(64).
       77  W-PWD                    PIC X(64).
       77  W-ST                     PIC X(16) VALUE "healthy".
       77  W-EXT                    PIC X(256) VALUE "ok".
       77  W-ERR                    PIC X(256) VALUE SPACES.
       77  OUT-TID                  PIC X(48).
       77  OUT-URL                  PIC X(256).
       77  OUT-WSEL                 PIC X(64).
       77  OUT-ESEL                 PIC X(64).
       77  OUT-PSRV                 PIC X(128).
       77  OUT-PPRO                 PIC X(16).
       77  OUT-PUSR                 PIC X(64).
       77  OUT-PPWD                 PIC X(64).
       77  N-DISP                   PIC Z(5)9.
       77  PRI                      PIC S9(9) COMP-5.
       LINKAGE SECTION.
       01  L-TASKS                  PIC S9(9) COMP-5.
       PROCEDURE DIVISION USING L-TASKS.
           MOVE L-TASKS TO W-COUNT
           IF W-COUNT > 2048
               MOVE 2048 TO W-COUNT
           END-IF
           IF W-COUNT < 1
               MOVE 1 TO W-COUNT
           END-IF

           CALL "FPPROXYCLEAR"
           MOVE "http" TO W-PRO
           MOVE "user" TO W-USR
           MOVE "pass" TO W-PWD
           PERFORM VARYING I FROM 1 BY 1 UNTIL I > 100
               MOVE I TO N-DISP
               MOVE SPACES TO W-ID W-SRV
               STRING "ub-p-" FUNCTION TRIM(N-DISP) INTO W-ID
               STRING "127.0.0.1:2" FUNCTION TRIM(N-DISP) INTO W-SRV
               CALL "FPPROXYADD" USING W-ID W-SRV W-PRO W-USR W-PWD W-GEO W-ST
           END-PERFORM

           CALL "fp_c_mono_ns" RETURNING T0-NS
           CALL "fp_c_save_batch_to_sqlite" USING
               W-BID W-BNAME W-COUNT W-URL-BASE W-UNIQ-ONE
               RETURNING RC
           CALL "fp_c_mono_ns" RETURNING T1-NS
           COMPUTE DB-MS = (T1-NS - T0-NS) / 1000000

           CALL "fp_c_mono_ns" RETURNING T1-NS
           CALL "FPQUEUERESET"
           PERFORM VARYING I FROM 1 BY 1 UNTIL I > W-COUNT
               MOVE I TO N-DISP
               MOVE SPACES TO W-ID W-NAME W-URL
               STRING "ub-t-" FUNCTION TRIM(N-DISP) INTO W-ID
               STRING "micro-" FUNCTION TRIM(N-DISP) INTO W-NAME
               STRING "http://127.0.0.1:8080/t-" FUNCTION TRIM(N-DISP) INTO W-URL
               COMPUTE PRI = FUNCTION MOD(I, 3) * 5
               CALL "FPQUEUEENQUEUE" USING W-ID W-NAME W-URL W-WSEL W-ESEL PRI
           END-PERFORM

           MOVE 0 TO RC
           PERFORM UNTIL RC NOT = 0
               CALL "FPQUEUEDEQUEUE" USING
                   W-GEO W-UNIQ-ONE
                   TI PI OUT-TID OUT-URL OUT-WSEL OUT-ESEL
                   OUT-PSRV OUT-PPRO OUT-PUSR OUT-PPWD
                   RETURNING RC
               IF RC = 0
                   CALL "FPQUEUECOMPLETE" USING
                       TI PI W-OK-ONE W-PID-DUM W-MS-DUM W-MS-DUM2
                       W-EXT W-ERR
               ELSE
                   MOVE -1 TO RC
               END-IF
           END-PERFORM
           CALL "fp_c_mono_ns" RETURNING T2-NS
           COMPUTE LEASE-MS = (T2-NS - T1-NS) / 1000000

           CALL "fp_c_print_microbench_json" USING
               W-COUNT W-PX-CNT DB-MS LEASE-MS
           MOVE 0 TO RETURN-CODE
           GOBACK.
       END PROGRAM FPBENCHMICRO.

       IDENTIFICATION DIVISION.
       PROGRAM-ID. FPBENCHREAL.
       DATA DIVISION.
       WORKING-STORAGE SECTION.
       COPY "FLOWPILOT-TYPES.cpy".
       77  I                        PIC S9(9) COMP-5.
       77  RC                       PIC S9(9) COMP-5.
       77  W-COUNT                  PIC S9(9) COMP-5.
       77  UNIQ-MODE                PIC S9(9) COMP-5.
       77  W-PRI-5                  PIC S9(9) COMP-5 VALUE 5.
       77  W-BID                    PIC X(48) VALUE "cobol-real-batch".
       77  W-BNAME                  PIC X(64) VALUE "cobol-bench".
       77  W-ID                     PIC X(48).
       77  W-NAME                   PIC X(64).
       77  W-URL                    PIC X(256).
       77  W-WSEL                   PIC X(64) VALUE "#out".
       77  W-ESEL                   PIC X(64) VALUE "#out".
       77  N-DISP                   PIC Z(5)9.
       77  IDX0                     PIC S9(9) COMP-5.
       LINKAGE SECTION.
       01  L-TASKS                  PIC S9(9) COMP-5.
       01  L-SLOTS                  PIC S9(9) COMP-5.
       01  L-URL-BASE               PIC X(256).
       01  L-PROXIES-FILE           PIC X(512).
       01  L-HEADLESS               PIC S9(9) COMP-5.
       01  L-JSON                   PIC S9(9) COMP-5.
       PROCEDURE DIVISION USING L-TASKS L-SLOTS
                                L-URL-BASE L-PROXIES-FILE
                                L-HEADLESS L-JSON.
           MOVE L-TASKS TO W-COUNT
           IF W-COUNT > 2048
               MOVE 2048 TO W-COUNT
           END-IF
           IF FUNCTION TRIM(L-PROXIES-FILE) NOT = SPACES
               CALL "fp_c_import_proxies_json_file" USING L-PROXIES-FILE RETURNING RC
               MOVE 1 TO UNIQ-MODE
           ELSE
               CALL "FPPROXYCLEAR"
               MOVE 0 TO UNIQ-MODE
           END-IF

           CALL "FPQUEUERESET"
           CALL "fp_c_save_batch_to_sqlite" USING
               W-BID W-BNAME W-COUNT L-URL-BASE UNIQ-MODE
               RETURNING RC

           PERFORM VARYING I FROM 1 BY 1 UNTIL I > W-COUNT
               COMPUTE IDX0 = I - 1
               MOVE IDX0 TO N-DISP
               MOVE SPACES TO W-ID W-NAME W-URL
               STRING "cobol-t-" FUNCTION TRIM(N-DISP) INTO W-ID
               STRING "cobol-bench-" FUNCTION TRIM(N-DISP) INTO W-NAME
               STRING FUNCTION TRIM(L-URL-BASE) FUNCTION TRIM(N-DISP) INTO W-URL
               CALL "FPQUEUEENQUEUE" USING W-ID W-NAME W-URL W-WSEL W-ESEL W-PRI-5
           END-PERFORM

           CALL "fp_c_run_cobol_parallel_pool" USING
               W-COUNT L-SLOTS UNIQ-MODE L-HEADLESS L-JSON L-PROXIES-FILE
               RETURNING RC
           MOVE RC TO RETURN-CODE
           GOBACK.
       END PROGRAM FPBENCHREAL.
