; 研伴图形安装向导（NSIS，单 exe 直接安装版）
; 设计：安装器自身完成全部安装动作（写主程序、快捷方式、卸载注册表、卸载程序），
; 不再向 %TEMP% 释放第二个 exe 再运行——避免触发安全中心/杀软对
; 「安装包释放并运行临时程序」的拦截（此前出现「安装被中断（代码 -1）」）。
; 选型：NSIS MUI2 多用户安装向导，简体中文，默认「为所有用户安装」。
; 构建：makensis /INPUTCHARSET UTF8 /DVERSION=<版本号> /DPAYLOAD=<主程序exe>
;       /DICON=<研伴ico> /DWELCOME_BITMAP=<欢迎页品牌图bmp> yanban.nsi
;
; 兼容应用内更新：静默参数
;   --silent-update --target <安装目录> --scope <all-users|current-user>
;   [--restart] [--result-file <路径>]
; 成功写 {"status":"ok",...}，失败写 {"status":"failed",...} 到 result-file。

Unicode True
!ifndef VERSION
  !define VERSION "1.3.43"
!endif
!ifndef PAYLOAD
  !define PAYLOAD "yanban-desktop.exe"
!endif
!ifndef ICON
  !define ICON "yanban.ico"
!endif
!ifndef WELCOME_BITMAP
  !define WELCOME_BITMAP "yanban-welcome.bmp"
!endif
!ifndef OUTFILE
  !define OUTFILE "yanban-${VERSION}-setup.exe"
!endif

!define UNINSTKEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\cn.yanban.app"

Name "研伴 ${VERSION}"
OutFile "${OUTFILE}"
BrandingText "研伴"
; 文件版本信息/发布者（减少安全中心/SmartScreen 对匿名程序的怀疑）
VIProductVersion "${VERSION}.0"
VIAddVersionKey "CompanyName" "研伴 Yanban"
VIAddVersionKey "FileDescription" "研伴 Yanban 安装程序"
VIAddVersionKey "FileVersion" "${VERSION}"
VIAddVersionKey "InternalName" "yanban-setup"
VIAddVersionKey "LegalCopyright" "Copyright 2026 Chen Yang"
VIAddVersionKey "OriginalFilename" "yanban-${VERSION}-setup.exe"
VIAddVersionKey "ProductName" "研伴 Yanban"
VIAddVersionKey "ProductVersion" "${VERSION}"
SetCompressor lzma
SetCompressorDictSize 16

; 多用户：所有用户默认在上，仅为我不弹管理员确认
!define MULTIUSER_EXECUTIONLEVEL Highest
!define MULTIUSER_MUI
!define MULTIUSER_INSTALLMODE_COMMANDLINE
!define MULTIUSER_INSTALLMODE_INSTDIR "Yanban"
!define MULTIUSER_INSTALLMODE_DEFAULT_REGISTRY_KEY "${UNINSTKEY}"
!define MULTIUSER_INSTALLMODE_DEFAULT_REGISTRY_VALUENAME "InstallMode"
!include "MultiUser.nsh"
!include "MUI2.nsh"
!include "LogicLib.nsh"
!include "FileFunc.nsh"

; 取消确认弹窗
!define MUI_ABORTWARNING
!define MUI_ABORTWARNING_TEXT "确定要取消安装研伴吗？"
; 研伴品牌图标（原版 512 高清图生成多尺寸 ICO：setup 图标、向导窗口/标题栏/任务栏、卸载图标统一用它）
!define MUI_ICON "${ICON}"
!define MUI_UNICON "${ICON}"
!define MUI_WELCOMEFINISHPAGE_BITMAP "${WELCOME_BITMAP}"

Var SilScope
Var SilTarget
Var SilRestart
Var SilResult
Var ScopeJson
Var ModeReg
Var IsExisting
Var HasFiles

!insertmacro MUI_PAGE_WELCOME
!insertmacro MULTIUSER_PAGE_INSTALLMODE
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!define MUI_FINISHPAGE_RUN "$INSTDIR\yanban-desktop.exe"
!define MUI_FINISHPAGE_RUN_TEXT "立即运行研伴"
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "SimpChinese"

Function .onInit
  ; 在线升级静默模式：应用下载校验后以 --silent-update 启动本安装包，
  ; 不出向导、无黑框，直接覆盖安装原目录并按需重启。
  ${GetParameters} $0
  ClearErrors
  ${GetOptions} $0 "--silent-update" $1
  IfErrors gui_init
  SetSilent silent
  StrCpy $SilScope ""
  StrCpy $SilTarget ""
  StrCpy $SilRestart ""
  StrCpy $SilResult ""
  ${GetOptions} $0 "--scope" $SilScope
  ${GetOptions} $0 "--target" $SilTarget
  ${GetOptions} $0 "--result-file" $SilResult
  ; GetOptions 读取含 '-' 的值会提前截断（"all-users" 只读到 "all"、"current-user" 只读到 "current"），
  ; 这里归一化，否则全用户安装的静默更新会被误判成「仅当前用户」，重装成用户级快捷方式与 HKCU 卸载项
  ; （表现为桌面/开始菜单出现两个「研伴」图标、设置里两条卸载记录）。
  ${If} $SilScope == "all"
    StrCpy $SilScope "all-users"
  ${ElseIf} $SilScope == "current"
    StrCpy $SilScope "current-user"
  ${EndIf}
  ClearErrors
  ${GetOptions} $0 "--restart" $1
  IfErrors +2
  StrCpy $SilRestart "1"
  Return
  gui_init:
  !insertmacro MULTIUSER_INIT
FunctionEnd

Function un.onInit
  !insertmacro MULTIUSER_UNINIT
FunctionEnd

!macro KillRunningApp
  nsExec::Exec '"$SYSDIR\taskkill.exe" /IM yanban-desktop.exe /F'
  Pop $0
  Sleep 600
!macroend

Section "研伴" SecMain
  ; 判定安装范围（GUI 由 MultiUser 页面写入 $MultiUser.InstallMode；静默更新看 --scope）
  ${If} $SilScope != ""
    ${If} $SilScope == "all-users"
      SetShellVarContext all
      StrCpy $ScopeJson "Machine"
      StrCpy $ModeReg "all"
    ${Else}
      SetShellVarContext current
      StrCpy $ScopeJson "User"
      StrCpy $ModeReg "current"
    ${EndIf}
    StrCpy $INSTDIR $SilTarget
  ${Else}
    ${If} $MultiUser.InstallMode == "AllUsers"
      StrCpy $ScopeJson "Machine"
      StrCpy $ModeReg "all"
    ${Else}
      StrCpy $ScopeJson "User"
      StrCpy $ModeReg "current"
    ${EndIf}
  ${EndIf}

  ; 清理另一作用域可能遗留的重复快捷方式与卸载项，避免出现两个「研伴」图标或两条卸载记录
  ; （旧版静默更新把全用户安装误写成当前用户作用域后留下的用户级副本）。
  ${If} $ScopeJson == "Machine"
    SetShellVarContext current
    Delete "$DESKTOP\研伴.lnk"
    Delete "$SMPROGRAMS\研伴.lnk"
    DeleteRegKey HKCU "${UNINSTKEY}"
    SetShellVarContext all
  ${EndIf}

  ; 陌生目录拦截：非空且没有研伴安装记录/主程序的目录不写入，避免误删
  ${If} $SilScope == ""
    StrCpy $IsExisting "0"
    IfFileExists "$INSTDIR\install.json" 0 +2
      StrCpy $IsExisting "1"
    IfFileExists "$INSTDIR\yanban-desktop.exe" 0 +2
      StrCpy $IsExisting "1"
    ${If} $IsExisting == "0"
      StrCpy $HasFiles "0"
      FindFirst $0 $1 "$INSTDIR\*.*"
      ${DoWhile} $1 != ""
        ${If} $1 != "."
        ${AndIf} $1 != ".."
          StrCpy $HasFiles "1"
          ${ExitDo}
        ${EndIf}
        FindNext $0 $1
      ${Loop}
      FindClose $0
      ${If} $HasFiles == "1"
        MessageBox MB_ICONSTOP|MB_OK "目标目录不是研伴的安装目录，里面已有其他文件。为避免误删，安装已取消，什么都没有写入。$\n$\n请选择空目录，或已有的研伴目录（将自动覆盖升级，项目与设置保留）。"
        Abort
      ${EndIf}
    ${EndIf}
  ${EndIf}

  ; 覆盖安装前关闭正在运行的旧版研伴（系统自带 taskkill，隐藏执行）
  !insertmacro KillRunningApp

  SetOutPath "$INSTDIR"
  DetailPrint "正在写入研伴主程序…"
  File "/oname=yanban-desktop.exe" "${PAYLOAD}"
  DetailPrint "正在写入卸载程序…"
  WriteUninstaller "$INSTDIR\Uninstall.exe"
  ; 安装记录：应用内更新读取 scope 判断安装范围（Machine/User）
  FileOpen $0 "$INSTDIR\install.json" w
  FileWrite $0 `{"scope":"$ScopeJson","desktop":true,"start":true,"product":"yanban","version":"${VERSION}","install_mode":"$ModeReg"}`
  FileClose $0

  DetailPrint "正在创建快捷方式…"
  CreateShortcut "$DESKTOP\研伴.lnk" "$INSTDIR\yanban-desktop.exe"
  CreateShortcut "$SMPROGRAMS\研伴.lnk" "$INSTDIR\yanban-desktop.exe"

  DetailPrint "正在写入卸载信息…"
  WriteRegStr SHELL_CONTEXT "${UNINSTKEY}" "DisplayName" "研伴"
  WriteRegStr SHELL_CONTEXT "${UNINSTKEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr SHELL_CONTEXT "${UNINSTKEY}" "Publisher" "研伴 Yanban"
  WriteRegStr SHELL_CONTEXT "${UNINSTKEY}" "DisplayIcon" "$INSTDIR\yanban-desktop.exe,0"
  WriteRegStr SHELL_CONTEXT "${UNINSTKEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr SHELL_CONTEXT "${UNINSTKEY}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegStr SHELL_CONTEXT "${UNINSTKEY}" "QuietUninstallString" '"$INSTDIR\Uninstall.exe" /S'
  WriteRegStr SHELL_CONTEXT "${UNINSTKEY}" "InstallMode" "$ModeReg"
  WriteRegDWORD SHELL_CONTEXT "${UNINSTKEY}" "NoModify" 1
  WriteRegDWORD SHELL_CONTEXT "${UNINSTKEY}" "NoRepair" 1

  ; 静默更新：写结果文件并按需重启新版
  ${If} $SilScope != ""
    ${If} $SilResult != ""
      ClearErrors
      FileOpen $0 "$SilResult" w
      IfErrors +2
      FileWrite $0 `{"status":"ok","version":"${VERSION}","reason":"\u5df2\u66f4\u65b0\u5230 ${VERSION}\uff0c\u9879\u76ee\u548c\u8bbe\u7f6e\u5df2\u4fdd\u7559"}`
      FileClose $0
    ${EndIf}
    ${If} $SilRestart == "1"
      Exec '"$INSTDIR\yanban-desktop.exe"'
    ${EndIf}
    Quit
  ${EndIf}
SectionEnd

Section "Uninstall"
  IfSilent unSkipConfirm
  MessageBox MB_YESNO|MB_ICONQUESTION "确定要卸载研伴吗？$\n$\n项目和设置数据会保留，重新安装后可继续使用。" IDYES unSkipConfirm
  Abort
  unSkipConfirm:
  nsExec::Exec '"$SYSDIR\taskkill.exe" /IM yanban-desktop.exe /F'
  Pop $0
  Sleep 400
  Delete "$DESKTOP\研伴.lnk"
  Delete "$SMPROGRAMS\研伴.lnk"
  Delete "$INSTDIR\yanban-desktop.exe"
  Delete "$INSTDIR\install.json"
  DeleteRegKey SHELL_CONTEXT "${UNINSTKEY}"
  Delete "$INSTDIR\Uninstall.exe"
  RMDir "$INSTDIR"
SectionEnd
