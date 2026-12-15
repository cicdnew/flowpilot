       IDENTIFICATION DIVISION.
       PROGRAM-ID. FLOWPILOTMAIN.
       DATA DIVISION.
       WORKING-STORAGE SECTION.
       COPY "FLOWPILOT-TYPES.cpy".
       77  WS-DATA-DIR              PIC X(512) VALUE SPACES.
       77  WS-MODE                  PIC X(32)  VALUE SPACES.
       77  WS-TASKS                 PIC S9(9) COMP-5 VALUE 10.
       77  WS-SLOTS                 PIC S9(9) COMP-5 VALUE 8.
       77  WS-URL-BASE              PIC X(256) VALUE SPACES.
       77  WS-PROXIES-FILE          PIC X(512) VALUE SPACES.
       77  WS-HEADLESS              PIC S9(9) COMP-5 VALUE 0.
       77  WS-JSON                  PIC S9(9) COMP-5 VALUE 0.
       77  WS-HOLD-MS               PIC S9(9) COMP-5 VALUE 2000.
       77  WS-ZERO                  PIC S9(9) COMP-5 VALUE 0.
       77  WS-ZERO-B                PIC S9(9) COMP-5 VALUE 0.
       77  WS-ONE                   PIC S9(9) COMP-5 VALUE 1.
       77  WS-PRI-1                 PIC S9(9) COMP-5 VALUE 1.
       77  WS-PRI-10                PIC S9(9) COMP-5 VALUE 10.
       77  WS-PID-1111              PIC S9(9) COMP-5 VALUE 1111.
       77  WS-PID-2222              PIC S9(9) COMP-5 VALUE 2222.
       77  WS-MS-10                 PIC S9(9) COMP-5 VALUE 10.
       77  WS-MS-20                 PIC S9(9) COMP-5 VALUE 20.
       77  WS-UB-500                PIC S9(9) COMP-5 VALUE 500.
       77  RC                       PIC S9(9) COMP-5 VALUE 0.
       77  UT-ID                    PIC X(48)  VALUE SPACES.
       77  UT-NAME                  PIC X(64)  VALUE SPACES.
       77  UT-URL                   PIC X(256) VALUE SPACES.
       77  UT-SEL1                  PIC X(64)  VALUE "#out".
       77  UT-SEL2                  PIC X(64)  VALUE "#out".
       77  UT-SRV                   PIC X(128) VALUE SPACES.
       77  UT-PRO                   PIC X(16)  VALUE "http".
       77  UT-USR                   PIC X(64)  VALUE SPACES.
       77  UT-PWD                   PIC X(64)  VALUE SPACES.
       77  UT-GEO                   PIC X(16)  VALUE "US".
       77  UT-ST                    PIC X(16)  VALUE "healthy".
       77  OUT-TID                  PIC X(48).
       77  OUT-URL                  PIC X(256).
       77  OUT-WSEL                 PIC X(64).
       77  OUT-ESEL                 PIC X(64).
       77  OUT-PSRV                 PIC X(128).
       77  OUT-PPRO                 PIC X(16).
       77  OUT-PUSR                 PIC X(64).
       77  OUT-PPWD                 PIC X(64).
       77  T-IDX1                   PIC S9(9) COMP-5.
       77  P-IDX1                   PIC S9(9) COMP-5.
       77  T-IDX2                   PIC S9(9) COMP-5.
       77  P-IDX2                   PIC S9(9) COMP-5.
       77  W-GEO                    PIC X(16) VALUE "US".
       77  W-EXT                    PIC X(256) VALUE "ok".
       77  W-ERR                    PIC X(256) VALUE SPACES.
       PROCEDURE DIVISION.
           CALL "fp_c_get_cli_arg_info" USING
               WS-DATA-DIR WS-MODE
               WS-TASKS WS-SLOTS WS-URL-BASE WS-PROXIES-FILE
               WS-HEADLESS WS-JSON WS-HOLD-MS
               RETURNING RC

           CALL "fp_c_init_runtime" USING WS-DATA-DIR RETURNING RC
           IF RC NOT = 0
               DISPLAY "ERROR: failed to initialize FlowPilot COBOL runtime" UPON SYSERR
               STOP RUN RETURNING 1
           END-IF

           CALL "fp_c_load_proxies_into_cobol" RETURNING RC

           EVALUATE FUNCTION TRIM(WS-MODE)
               WHEN "gui-probe"
                   CALL "fp_c_run_cobol_gui" USING WS-HOLD-MS WS-ONE RETURNING RC
               WHEN "bench"
                   CALL "FPBENCHREAL" USING
                       WS-TASKS WS-SLOTS
                       WS-URL-BASE WS-PROXIES-FILE
                       WS-HEADLESS WS-JSON
                       RETURNING RC
               WHEN "microbench"
                   CALL "FPBENCHMICRO" USING WS-TASKS RETURNING RC
               WHEN "test"
                   PERFORM RUN-UNIT-SELF-TEST
               WHEN OTHER
                   CALL "fp_c_run_cobol_gui" USING WS-ZERO WS-ZERO-B RETURNING RC
           END-EVALUATE

           CALL "fp_c_shutdown_runtime"
           STOP RUN RETURNING RC.

       RUN-UNIT-SELF-TEST.
           CALL "FPPROXYCLEAR"
           MOVE "p1" TO UT-ID
           MOVE "127.0.0.1:10001" TO UT-SRV
           MOVE "u1" TO UT-USR
           MOVE "pw1" TO UT-PWD
           CALL "FPPROXYADD" USING UT-ID UT-SRV UT-PRO UT-USR UT-PWD UT-GEO UT-ST
           MOVE "p2" TO UT-ID
           MOVE "127.0.0.1:10002" TO UT-SRV
           MOVE "u2" TO UT-USR
           MOVE "pw2" TO UT-PWD
           CALL "FPPROXYADD" USING UT-ID UT-SRV UT-PRO UT-USR UT-PWD UT-GEO UT-ST

           CALL "FPQUEUERESET"
           MOVE "t1" TO UT-ID
           MOVE "low-pri" TO UT-NAME
           MOVE "http://127.0.0.1/1" TO UT-URL
           CALL "FPQUEUEENQUEUE" USING UT-ID UT-NAME UT-URL UT-SEL1 UT-SEL2 WS-PRI-1
           MOVE "t2" TO UT-ID
           MOVE "high-pri" TO UT-NAME
           MOVE "http://127.0.0.1/2" TO UT-URL
           CALL "FPQUEUEENQUEUE" USING UT-ID UT-NAME UT-URL UT-SEL1 UT-SEL2 WS-PRI-10

           CALL "FPQUEUEDEQUEUE" USING
               W-GEO WS-ONE
               T-IDX1 P-IDX1 OUT-TID OUT-URL OUT-WSEL OUT-ESEL
               OUT-PSRV OUT-PPRO OUT-PUSR OUT-PPWD
               RETURNING RC
           IF RC NOT = 0 OR FUNCTION TRIM(OUT-TID) NOT = "t2"
               DISPLAY "FAIL: rc=" RC " priority dequeue expected t2, got [" FUNCTION TRIM(OUT-TID) "]"
               MOVE 1 TO RC
               EXIT PARAGRAPH
           END-IF
           CALL "FPQUEUEDEQUEUE" USING
               W-GEO WS-ONE
               T-IDX2 P-IDX2 OUT-TID OUT-URL OUT-WSEL OUT-ESEL
               OUT-PSRV OUT-PPRO OUT-PUSR OUT-PPWD
               RETURNING RC
           IF RC NOT = 0 OR P-IDX1 = P-IDX2
               DISPLAY "FAIL: unique proxy collision P1=" P-IDX1 " P2=" P-IDX2
               MOVE 1 TO RC
               EXIT PARAGRAPH
           END-IF
           CALL "FPQUEUECOMPLETE" USING
               T-IDX1 P-IDX1 WS-ONE WS-PID-1111 WS-MS-10 WS-MS-20 W-EXT W-ERR
           CALL "FPQUEUECOMPLETE" USING
               T-IDX2 P-IDX2 WS-ONE WS-PID-2222 WS-MS-10 WS-MS-20 W-EXT W-ERR
           IF WS-M-COMPLETED NOT = 2 OR P-LEASED(P-IDX1) NOT = 0 OR P-LEASED(P-IDX2) NOT = 0
               DISPLAY "FAIL: completion/lease release invariant failed"
               MOVE 1 TO RC
               EXIT PARAGRAPH
           END-IF
           CALL "FPBENCHMICRO" USING WS-UB-500 RETURNING RC
           DISPLAY "COBOL_UNIT_TEST_PASSED"
           MOVE 0 TO RC.
       END PROGRAM FLOWPILOTMAIN.
